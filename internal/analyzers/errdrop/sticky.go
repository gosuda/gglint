package errdrop

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"

	"github.com/gosuda/gglint/internal/flow"
)

type sticky struct{}

func (*sticky) AFact() {}

func computeSticky(pass *analysis.Pass) map[*types.Func]bool {
	out := map[*types.Func]bool{}
	decls, objs := stickyCandidates(pass)
	fields := map[*types.Func]string{}
	for i, fd := range decls {
		if f, ok := stickyStoredField(pass, fd, objs[i]); ok {
			fields[originOf(objs[i])] = f
		}
	}
	for i := range decls {
		origin := originOf(objs[i])
		f, ok := fields[origin]
		if !ok {
			continue
		}
		if hasFieldGetter(pass, decls, objs, origin, f) {
			out[origin] = true
		}
	}
	return out
}

func stickyCandidates(pass *analysis.Pass) ([]*ast.FuncDecl, []*types.Func) {
	decls := []*ast.FuncDecl{}
	objs := []*types.Func{}
	for _, f := range pass.Files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil || fd.Recv == nil {
				continue
			}
			obj, ok := pass.TypesInfo.Defs[fd.Name].(*types.Func)
			if !ok {
				continue
			}
			decls = append(decls, fd)
			objs = append(objs, obj)
		}
	}
	return decls, objs
}

func stickyStoredField(pass *analysis.Pass, fd *ast.FuncDecl, obj *types.Func) (string, bool) {
	recv := stickyRecv(obj)
	if recv == nil || !stickyErrorResult(obj) {
		return "", false
	}
	return stickyReturnField(pass, fd, recv)
}

func stickyReturnField(pass *analysis.Pass, fd *ast.FuncDecl, recv *types.Var) (string, bool) {
	var field *ast.SelectorExpr
	holds := true
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if !holds {
			return false
		}
		if _, isLit := n.(*ast.FuncLit); isLit {
			return false
		}
		ret, isRet := n.(*ast.ReturnStmt)
		if !isRet {
			return true
		}
		if len(ret.Results) != 1 {
			holds = false
			return false
		}
		field, holds = returnedField(pass.TypesInfo, ret.Results[0], recv, field)
		return holds
	})
	if !holds || field == nil {
		return "", false
	}
	key, ok := flow.KeyOf(pass.TypesInfo, field)
	if !ok || receiverRebound(pass.TypesInfo, fd.Body, key) {
		return "", false
	}
	return field.Sel.Name, true
}

func stickyRecv(obj *types.Func) *types.Var {
	sig, ok := obj.Type().(*types.Signature)
	if !ok || sig.Recv() == nil || sig.Recv().Name() == "" {
		return nil
	}
	return sig.Recv()
}

func stickyErrorResult(obj *types.Func) bool {
	sig, ok := obj.Type().(*types.Signature)
	if !ok || sig.Results() == nil || sig.Results().Len() != 1 {
		return false
	}
	return isError(sig.Results().At(0).Type())
}

func returnedField(info *types.Info, e ast.Expr, recv *types.Var, field *ast.SelectorExpr) (*ast.SelectorExpr, bool) {
	if isNilIdent(info, e) {
		return field, true
	}
	sel, ok := ast.Unparen(e).(*ast.SelectorExpr)
	if !ok {
		return nil, false
	}
	id, ok := ast.Unparen(sel.X).(*ast.Ident)
	if !ok || info.Uses[id] != recv {
		return nil, false
	}
	// A value receiver can retain an error through an embedded pointer,
	// but a direct field on the receiver copy dies with the call.
	selected := info.Selections[sel]
	if selected == nil || selected.Kind() != types.FieldVal || !selected.Indirect() {
		return nil, false
	}
	return sel, field == nil || field.Sel.Name == sel.Sel.Name
}

// A promoted field may live behind an embedded pointer installed only on
// the receiver copy. Include captured writes and escapes of the local slot.
func receiverRebound(info *types.Info, body *ast.BlockStmt, field flow.Key) bool {
	for n := range ast.Preorder(body) {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if rebindsField(info, field, n.Lhs...) {
				return true
			}
		case *ast.RangeStmt:
			if rebindsField(info, field, n.Key, n.Value) {
				return true
			}
		case *ast.UnaryExpr:
			if n.Op == token.AND && rebindsField(info, field, n.X) {
				return true
			}
		}
	}
	return false
}

func rebindsField(info *types.Info, field flow.Key, targets ...ast.Expr) bool {
	for _, target := range targets {
		switch t := ast.Unparen(target).(type) {
		case *ast.Ident:
			if info.Uses[t] == field.Root {
				return true
			}
		case *ast.SelectorExpr:
			if rebindsEmbeddedPointer(info, field, t) {
				return true
			}
		}
	}
	return false
}

func rebindsEmbeddedPointer(info *types.Info, field flow.Key, sel *ast.SelectorExpr) bool {
	// Writes through an existing pointer are visible to the caller.
	if s := info.Selections[sel]; s == nil || s.Indirect() {
		return false
	}
	k, ok := flow.KeyOf(info, sel)
	return ok && k.Root == field.Root && strings.HasPrefix(field.Path, k.Path+".")
}

func hasFieldGetter(pass *analysis.Pass, decls []*ast.FuncDecl, objs []*types.Func, self *types.Func, field string) bool {
	base := recvBaseName(self)
	if base == nil {
		return false
	}
	for i, fd := range decls {
		if originOf(objs[i]) == self {
			continue
		}
		if recvBaseName(objs[i]) == nil || recvBaseName(objs[i]).Origin() != base.Origin() {
			continue
		}
		if methodReturnsField(pass, fd, objs[i], field) {
			return true
		}
	}
	return false
}

func recvBaseName(obj *types.Func) *types.Named {
	sig, ok := obj.Type().(*types.Signature)
	if !ok || sig.Recv() == nil {
		return nil
	}
	t := sig.Recv().Type()
	if ptr, isPtr := t.(*types.Pointer); isPtr {
		t = ptr.Elem()
	}
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return nil
	}
	return named
}

func methodReturnsField(pass *analysis.Pass, fd *ast.FuncDecl, obj *types.Func, field string) bool {
	sig, ok := obj.Type().(*types.Signature)
	if !ok || sig.Recv() == nil {
		return false
	}
	recv := sig.Recv()
	found := false
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if _, isLit := n.(*ast.FuncLit); isLit {
			return false
		}
		ret, isRet := n.(*ast.ReturnStmt)
		if !isRet {
			return true
		}
		if returnYieldsField(pass, ret, recv, field) {
			found = true
			return false
		}
		return true
	})
	return found
}

func returnYieldsField(pass *analysis.Pass, ret *ast.ReturnStmt, recv *types.Var, field string) bool {
	for _, res := range ret.Results {
		sel, ok := ast.Unparen(res).(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != field {
			continue
		}
		id, ok := ast.Unparen(sel.X).(*ast.Ident)
		if ok && pass.TypesInfo.Uses[id] == recv {
			return true
		}
	}
	return false
}

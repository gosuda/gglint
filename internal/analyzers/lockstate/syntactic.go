package lockstate

import (
	"go/ast"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"

	"github.com/gosuda/gglint/internal/flow"
	"github.com/gosuda/gglint/internal/inspection"
)

func runDeferloop(pass *analysis.Pass) (any, error) {
	for cur := range inspection.Of(pass).Root().Preorder((*ast.FuncDecl)(nil), (*ast.FuncLit)(nil)) {
		checkDeferloop(pass, cur.Node())
	}
	return nil, nil
}

func checkDeferloop(pass *analysis.Pass, fn ast.Node) {
	g := flow.NewGraph(pass, fn)
	if g == nil {
		return
	}

	loops := flow.Loops(fn)
	for _, loop := range loops {
		memo := map[flow.Key]bool{}
		for i := range loop.Body.List {
			checkLoopDefer(pass, g, loops, loop, i, memo)
		}
	}
}

func checkLoopDefer(pass *analysis.Pass, g *flow.Graph, loops []flow.Loop, loop flow.Loop, i int, memo map[flow.Key]bool) {
	ds, ok := loop.Body.List[i].(*ast.DeferStmt)
	if !ok {
		return
	}
	dk, dm, ok := mutexKey(pass.TypesInfo, ds.Call)
	if !ok {
		return
	}
	lockStmt, ok := loopLockStmt(pass, loop.Body.List[:i], dk, dm)
	if !ok {
		return
	}
	if !reachesSameLock(pass.TypesInfo, g, ds, lockStmt, dk) {
		return
	}
	skip, known := memo[dk]
	if !known {
		_, inner := flow.RepeatedLoops(pass.TypesInfo, loops, ds, dk.Root)
		skip = inner.Body == nil || receiverReplaced(pass.TypesInfo, inner, dk) ||
			loopUnlocks(pass, loop.Body.List, dk)
		memo[dk] = skip
	}
	if skip {
		return
	}
	recv := recvText(pass.TypesInfo, ds.Call)
	pass.Reportf(ds.Call.Pos(), "the deferred unlock runs at function exit, so the second iteration locks %s while it is held: unlock at the end of each iteration", recv)
}

// After a break, the only path back to the lock may run through an outer
// loop that declares a new receiver or replaces one of its fields.
func reachesSameLock(info *types.Info, g *flow.Graph, from, to ast.Stmt, key flow.Key) bool {
	decl := key.Root.Pos()
	return g.Reaches(from, to, func(n ast.Node) bool {
		return (n.Pos() <= decl && decl < n.End()) || flow.Assigns(info, n, key)
	})
}

func receiverReplaced(info *types.Info, loop flow.Loop, key flow.Key) bool {
	if headerDeclares(info, loop.Stmt, key) || reassignsRoot(info, loop.Body, key) {
		return true
	}
	f, ok := loop.Stmt.(*ast.ForStmt)
	return ok && f.Post != nil && reassignsRoot(info, f.Post, key)
}

func headerDeclares(info *types.Info, loop ast.Node, key flow.Key) bool {
	switch n := loop.(type) {
	case *ast.RangeStmt:
		return declaresRoot(info, n.Key, key) || declaresRoot(info, n.Value, key)
	case *ast.ForStmt:
		return initDeclaresRoot(info, n.Init, key)
	}
	return false
}

func declaresRoot(info *types.Info, e ast.Expr, key flow.Key) bool {
	id, ok := e.(*ast.Ident)
	if !ok || id.Name == "_" {
		return false
	}
	if v, ok := info.Defs[id]; ok {
		return v == key.Root
	}
	return info.Uses[id] == key.Root
}

func initDeclaresRoot(info *types.Info, init ast.Stmt, key flow.Key) bool {
	switch n := init.(type) {
	case *ast.AssignStmt:
		return lhsDeclaresRoot(info, n.Lhs, key)
	case *ast.DeclStmt:
		return declDeclaresRoot(info, n.Decl, key)
	}
	return false
}

func lhsDeclaresRoot(info *types.Info, lhs []ast.Expr, key flow.Key) bool {
	for _, e := range lhs {
		if declaresRoot(info, e, key) {
			return true
		}
	}
	return false
}

func declDeclaresRoot(info *types.Info, d ast.Decl, key flow.Key) bool {
	gd, ok := d.(*ast.GenDecl)
	if !ok {
		return false
	}
	for _, spec := range gd.Specs {
		if vs, ok := spec.(*ast.ValueSpec); ok && lhsDeclaresRoot(info, identExprs(vs.Names), key) {
			return true
		}
	}
	return false
}

func identExprs(ids []*ast.Ident) []ast.Expr {
	out := make([]ast.Expr, 0, len(ids))
	for _, id := range ids {
		out = append(out, id)
	}
	return out
}

func matchLock(deferMethod string) string {
	if deferMethod == methodUnlock {
		return methodLock
	}
	if deferMethod == methodRUnlock {
		return methodRLock
	}
	return ""
}

func loopLockStmt(pass *analysis.Pass, before []ast.Stmt, key flow.Key, deferMethod string) (ast.Stmt, bool) {
	want := matchLock(deferMethod)
	if want == "" {
		return nil, false
	}
	for _, st := range before {
		if stmtIsLock(pass, st, key, want) {
			return st, true
		}
	}
	return nil, false
}

func stmtIsLock(pass *analysis.Pass, st ast.Stmt, key flow.Key, want string) bool {
	es, ok := st.(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := ast.Unparen(es.X).(*ast.CallExpr)
	if !ok {
		return false
	}
	k, m, ok := mutexKey(pass.TypesInfo, call)
	return ok && k == key && m == want
}

func loopUnlocks(pass *analysis.Pass, list []ast.Stmt, key flow.Key) bool {
	for _, st := range list {
		if stmtIsLock(pass, st, key, methodUnlock) || stmtIsLock(pass, st, key, methodRUnlock) {
			return true
		}
	}
	return false
}

func runTrylock(pass *analysis.Pass) (any, error) {
	for cur := range inspection.Of(pass).Root().Preorder((*ast.FuncDecl)(nil), (*ast.FuncLit)(nil)) {
		checkTrylock(pass, cur.Node())
	}
	return nil, nil
}

func checkTrylock(pass *analysis.Pass, fn ast.Node) {
	var fnLit *ast.FuncLit
	if l, ok := fn.(*ast.FuncLit); ok {
		fnLit = l
	}
	ast.Inspect(fn, func(n ast.Node) bool {
		if l, ok := n.(*ast.FuncLit); ok && l != fnLit {
			return false
		}
		switch n := n.(type) {
		case *ast.ExprStmt:
			checkTryExpr(pass, n.X)
		case *ast.AssignStmt:
			checkTryBindings(pass, n.Lhs, n.Rhs)
		case *ast.ValueSpec:
			checkTryBindings(pass, identExprs(n.Names), n.Values)
		case *ast.DeferStmt:
			checkTryExpr(pass, n.Call)
		case *ast.GoStmt:
			checkTryExpr(pass, n.Call)
		}
		return true
	})
}

func checkTryExpr(pass *analysis.Pass, expr ast.Expr) {
	call, m, recv, ok := tryCall(pass.TypesInfo, expr)
	if !ok {
		return
	}
	pass.Reportf(call.Pos(), "the result of %s.%s is dropped, so the code below runs whether or not the lock was taken: branch on the result, or call %s.%s", recv, m, recv, lockForTry(m))
}

func checkTryBindings(pass *analysis.Pass, lhs, rhs []ast.Expr) {
	if len(lhs) != len(rhs) {
		return
	}
	for i, dest := range lhs {
		if id, ok := ast.Unparen(dest).(*ast.Ident); ok && id.Name == "_" {
			checkTryExpr(pass, rhs[i])
		}
	}
}

func tryCall(info *types.Info, e ast.Expr) (call *ast.CallExpr, method, recv string, ok bool) {
	call, ok = ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return nil, "", "", false
	}
	var m string
	var k flow.Key
	k, m, ok = mutexKey(info, call)
	if !ok || k.Root == nil {
		return nil, "", "", false
	}
	if m != methodTryLock && m != methodTryRLock {
		return nil, "", "", false
	}
	return call, m, recvText(info, call), true
}

func lockForTry(m string) string {
	if m == methodTryRLock {
		return methodRLock
	}
	return methodLock
}

func runSelfcopy(pass *analysis.Pass) (any, error) {
	for cur := range inspection.Of(pass).Root().Preorder((*ast.FuncDecl)(nil)) {
		checkSelfcopy(pass, cur.Node())
	}
	return nil, nil
}

func checkSelfcopy(pass *analysis.Pass, fn ast.Node) {
	fd, ok := fn.(*ast.FuncDecl)
	if !ok {
		return
	}
	rv, ok := valueRecv(pass.TypesInfo, fd)
	if !ok {
		return
	}
	ast.Inspect(fn, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		checkSelfcopyCall(pass, rv, call)
		return true
	})
}

func valueRecv(info *types.Info, fd *ast.FuncDecl) (*types.Var, bool) {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return nil, false
	}
	f := fd.Recv.List[0]
	if _, ok := f.Type.(*ast.StarExpr); ok {
		return nil, false
	}
	if len(f.Names) == 0 {
		return nil, false
	}
	v, ok := info.Defs[f.Names[0]].(*types.Var)
	if !ok {
		return nil, false
	}
	return v, true
}

func checkSelfcopyCall(pass *analysis.Pass, rv *types.Var, call *ast.CallExpr) {
	k, m, ok := mutexKey(pass.TypesInfo, call)
	if !ok {
		return
	}
	if m != methodLock && m != methodRLock {
		return
	}
	if k.Root != rv {
		return
	}
	if pathHasPointer(rv.Type(), k.Path) {
		return
	}
	recv := recvText(pass.TypesInfo, call)
	pass.Reportf(call.Pos(), "this method has a value receiver, so it locks a copy of %s: other callers are not excluded, and a caller that already holds the lock makes this Lock wait forever: use a pointer receiver", recv)
}

func pathHasPointer(root types.Type, path string) bool {
	cur := root
	for part := range strings.SplitSeq(path, ".") {
		if part == "" {
			continue
		}
		ft, ok := fieldType(cur, part)
		if !ok {
			return true
		}
		if _, ok := ft.Underlying().(*types.Pointer); ok {
			return true
		}
		cur = ft
	}
	return false
}

func fieldType(cur types.Type, name string) (types.Type, bool) {
	st, ok := cur.Underlying().(*types.Struct)
	if !ok {
		return nil, false
	}
	for field := range st.Fields() {
		if field.Name() == name {
			return field.Type(), true
		}
	}
	return nil, false
}

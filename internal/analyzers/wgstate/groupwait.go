package wgstate

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/ctrlflow"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/types/typeutil"

	"github.com/gosuda/gglint/internal/flow"
)

var groupwaitAnalyzer = &analysis.Analyzer{
	Name:     "groupwait",
	Doc:      "report an errgroup Wait inside a function literal passed to Go or TryGo of the same group; a named function passed to Go is not checked, and a Wait in a nested function literal or go statement is not reported",
	Requires: []*analysis.Analyzer{inspect.Analyzer, ctrlflow.Analyzer},
	Run:      runGroupwait,
}

func runGroupwait(pass *analysis.Pass) (any, error) {
	eachFunc(pass, func(fn ast.Node) {
		checkGroupwait(pass, fn)
	})
	return nil, nil
}

func checkGroupwait(pass *analysis.Pass, fn ast.Node) {
	body := funcBody(fn)
	if body == nil {
		return
	}
	ast.Inspect(body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		if call, ok := n.(*ast.CallExpr); ok {
			checkGroupCall(pass, call)
		}
		return true
	})
}

func checkGroupCall(pass *analysis.Pass, call *ast.CallExpr) {
	sp, ok := flow.GroupSpawn(pass.TypesInfo, call)
	if !ok || sp.Group.Root == nil || sp.Body == nil || sp.Body.Body == nil {
		return
	}
	original := originalGroupKey(pass.TypesInfo, pass.Files, sp.Group)
	waits, writes := groupWaitSites(pass.TypesInfo, sp.Body, sp.Group, original)
	if len(waits) == 0 {
		return
	}
	graph := flow.NewGraph(pass, sp.Body)
	// A self-wait remains possible if any path reaches Wait with the
	// original receiver. The arguments are evaluated before an assignment.
	transfer := func(n ast.Node, original bool) bool {
		return groupTransfer(writes, n, original)
	}
	flow.Forward(graph, true, transfer, func(a, b bool) bool { return a || b }, func(n ast.Node, original bool) {
		if original {
			reportGroupWaits(pass, graph, n, waits)
		}
	})
}

func groupTransfer(writes map[ast.Node]receiverWrite, n ast.Node, original bool) bool {
	switch writes[n] {
	case writeReplace:
		return false
	case writePreserve, writeUnknown:
		return true
	case writeNone:
		return original
	}
	return original
}

type receiverWrite uint8

const (
	writeNone receiverWrite = iota
	writeUnknown
	writePreserve
	writeReplace
)

func groupWaitSites(info *types.Info, lit *ast.FuncLit, k, original flow.Key) (waitsOut []*ast.CallExpr, writesOut map[ast.Node]receiverWrite) {
	var waits []*ast.CallExpr
	writes := make(map[ast.Node]receiverWrite)
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit, *ast.GoStmt:
			return false
		case *ast.CallExpr:
			if isGroupWait(info, n, k) {
				waits = append(waits, n)
			}
		case *ast.AssignStmt:
			if flow.Assigns(info, n, k) {
				writes[n] = assignmentWrite(info, n, k, original)
			}
		case *ast.RangeStmt:
			if flow.Assigns(info, n, k) {
				// The CFG represents a range header by its expression. Its
				// assignment happens only on the iteration edge, so retain the
				// original receiver as a possibility.
				writes[n.X] = writeUnknown
			}
		}
		return true
	})
	return waits, writes
}

func originalGroupKey(info *types.Info, files []*ast.File, key flow.Key) flow.Key {
	if key.Path != "" {
		return key
	}
	if rhs := definingValue(info, files, key.Root); rhs != nil {
		if pointee, ok := addressedObject(info, rhs); ok {
			return pointee
		}
	}
	return key
}

func definingValue(info *types.Info, files []*ast.File, root types.Object) ast.Expr {
	var out ast.Expr
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			if out != nil {
				return false
			}
			switch n := n.(type) {
			case *ast.AssignStmt:
				out = definedRHS(info, n.Lhs, n.Rhs, root)
			case *ast.ValueSpec:
				out = definedRHS(info, identExprs(n.Names), n.Values, root)
			}
			return out == nil
		})
		if out != nil {
			break
		}
	}
	return out
}

func definedRHS(info *types.Info, lhs, rhs []ast.Expr, root types.Object) ast.Expr {
	if len(lhs) != len(rhs) {
		return nil
	}
	for i, target := range lhs {
		id, ok := ast.Unparen(target).(*ast.Ident)
		if ok && info.Defs[id] == root {
			return rhs[i]
		}
	}
	return nil
}

func identExprs(ids []*ast.Ident) []ast.Expr {
	out := make([]ast.Expr, 0, len(ids))
	for _, id := range ids {
		out = append(out, id)
	}
	return out
}

func addressedObject(info *types.Info, rhs ast.Expr) (flow.Key, bool) {
	u, ok := ast.Unparen(rhs).(*ast.UnaryExpr)
	if !ok || u.Op != token.AND {
		return flow.Key{}, false
	}
	return flow.KeyOf(info, u.X)
}

func assignmentWrite(info *types.Info, assign *ast.AssignStmt, key, original flow.Key) receiverWrite {
	out := writeNone
	for i, lhs := range assign.Lhs {
		if !targetMatches(info, lhs, key) {
			continue
		}
		if len(assign.Lhs) != len(assign.Rhs) {
			return writeUnknown
		}
		out = maxWrite(out, rhsWrite(info, assign.Rhs[i], original))
	}
	if out == writeNone {
		return writeUnknown
	}
	return out
}

func targetMatches(info *types.Info, lhs ast.Expr, key flow.Key) bool {
	k, ok := flow.KeyOf(info, lhs)
	return ok && k.Root == key.Root && (k.Path == key.Path || len(key.Path) > len(k.Path) && key.Path[:len(k.Path)+1] == k.Path+".")
}

func rhsWrite(info *types.Info, rhs ast.Expr, original flow.Key) receiverWrite {
	switch x := ast.Unparen(rhs).(type) {
	case *ast.UnaryExpr:
		if x.Op != token.AND {
			return writeUnknown
		}
		if _, ok := ast.Unparen(x.X).(*ast.CompositeLit); ok {
			return writeReplace
		}
		k, ok := flow.KeyOf(info, x.X)
		if !ok {
			return writeUnknown
		}
		if k == original {
			return writePreserve
		}
		return writeReplace
	case *ast.CallExpr:
		if isNewCall(info, x) {
			return writeReplace
		}
	}
	return writeUnknown
}

func isNewCall(info *types.Info, call *ast.CallExpr) bool {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok || len(call.Args) != 1 {
		return false
	}
	b, ok := info.Uses[id].(*types.Builtin)
	return ok && b.Name() == "new"
}

func maxWrite(a, b receiverWrite) receiverWrite {
	if a == writeReplace || b == writeReplace {
		return writeReplace
	}
	if a == writeUnknown || b == writeUnknown {
		return writeUnknown
	}
	if a == writePreserve || b == writePreserve {
		return writePreserve
	}
	return writeNone
}

func reportGroupWaits(pass *analysis.Pass, g *flow.Graph, n ast.Node, waits []*ast.CallExpr) {
	for _, wait := range waits {
		if g.SameNode(n, wait) {
			pass.Reportf(wait.Pos(), "this Wait can run inside a function of the same group, so it waits for itself and never returns: move the Wait to the goroutine that started the group, and return this function's error instead")
		}
	}
}

func isGroupWait(info *types.Info, call *ast.CallExpr, k flow.Key) bool {
	fn := typeutil.StaticCallee(info, call)
	if fn == nil || fn.FullName() != "(*golang.org/x/sync/errgroup.Group).Wait" {
		return false
	}
	wk, ok := flow.MethodKey(info, call)
	return ok && wk == k
}

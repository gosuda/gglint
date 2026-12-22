package wgstate

import (
	"go/ast"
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
	waits, writes := groupWaitSites(pass.TypesInfo, sp.Body, sp.Group)
	if len(waits) == 0 {
		return
	}
	graph := flow.NewGraph(pass, sp.Body)
	// A self-wait remains possible if any path reaches Wait with the
	// original receiver. The arguments are evaluated before an assignment.
	transfer := func(n ast.Node, original bool) bool { return original && !writes[n] }
	flow.Forward(graph, true, transfer, func(a, b bool) bool { return a || b }, func(n ast.Node, original bool) {
		if original {
			reportGroupWaits(pass, graph, n, waits)
		}
	})
}

func groupWaitSites(info *types.Info, lit *ast.FuncLit, k flow.Key) (waitsOut []*ast.CallExpr, writesOut map[ast.Node]bool) {
	var waits []*ast.CallExpr
	writes := make(map[ast.Node]bool)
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
				writes[n] = true
			}
		case *ast.RangeStmt:
			if flow.Assigns(info, n, k) {
				// The CFG represents a range header by its expression.
				writes[n.X] = true
			}
		}
		return true
	})
	return waits, writes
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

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
	findGroupWaits(pass, sp.Body, sp.Group)
}

func findGroupWaits(pass *analysis.Pass, lit *ast.FuncLit, k flow.Key) {
	info := pass.TypesInfo
	var waits []*ast.CallExpr
	var writes []ast.Node
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit, *ast.GoStmt:
			return false
		case *ast.CallExpr:
			if isGroupWait(info, n, k) {
				waits = append(waits, n)
			}
		case *ast.AssignStmt, *ast.RangeStmt:
			if flow.Assigns(info, n, k) {
				writes = append(writes, n)
			}
		}
		return true
	})
	if len(waits) == 0 {
		return
	}
	var graph *flow.Graph
	if len(writes) != 0 {
		graph = flow.NewGraph(pass, lit)
	}
	for _, call := range waits {
		if receiverChanged(graph, writes, call) {
			continue
		}
		pass.Reportf(call.Pos(), "this Wait runs inside a function of the same group, so it waits for itself and never returns: move the Wait to the goroutine that started the group, and return this function's error instead")
	}
}

func receiverChanged(g *flow.Graph, writes []ast.Node, call *ast.CallExpr) bool {
	for _, write := range writes {
		if g == nil || g.Reaches(write, call, nil) {
			return true
		}
	}
	return false
}

func isGroupWait(info *types.Info, call *ast.CallExpr, k flow.Key) bool {
	fn := typeutil.StaticCallee(info, call)
	if fn == nil || fn.FullName() != "(*golang.org/x/sync/errgroup.Group).Wait" {
		return false
	}
	wk, ok := flow.MethodKey(info, call)
	return ok && wk == k
}

package wgstate

import (
	"go/ast"
	"go/types"
	"slices"

	"github.com/gosuda/gglint/internal/flow"
)

func unconditionalLiteralStatement(parents map[ast.Node]ast.Node, stmt ast.Stmt) bool {
	lit := enclosingFuncLiteral(parents, stmt)
	if lit == nil || lit.Body == nil {
		return false
	}
	for cur := ast.Node(stmt); cur != lit; {
		parent := parents[cur]
		if _, ok := parent.(*ast.FuncLit); ok {
			return true
		}
		if controlBoundary(parent) {
			return false
		}
		block, ok := parent.(*ast.BlockStmt)
		if !ok {
			cur = parent
			continue
		}
		if !unconditionalBlockPosition(block, cur) {
			return false
		}
		cur = parent
	}
	return true
}

func controlBoundary(node ast.Node) bool {
	switch node.(type) {
	case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt, *ast.CaseClause, *ast.CommClause, *ast.GoStmt, *ast.DeferStmt:
		return true
	}
	return false
}

func unconditionalBlockPosition(block *ast.BlockStmt, cur ast.Node) bool {
	curStmt, ok := cur.(ast.Stmt)
	if !ok {
		return false
	}
	index := slices.Index(block.List, curStmt)
	if index < 0 {
		return false
	}
	return !slices.ContainsFunc(block.List[:index], func(stmt ast.Stmt) bool { return containsControlExit(stmt) })
}

func containsControlExit(node ast.Node) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		if _, nested := n.(*ast.FuncLit); nested && n != node {
			return false
		}
		switch n.(type) {
		case *ast.ReturnStmt, *ast.BranchStmt:
			found = true
		}
		return !found
	})
	return found
}

func invokedLiteral(call *ast.CallExpr) *ast.FuncLit {
	lit, ok := ast.Unparen(call.Fun).(*ast.FuncLit)
	if !ok {
		return nil
	}
	return lit
}

func directLiteralInvocations(lit *ast.FuncLit) []*ast.CallExpr {
	var calls []*ast.CallExpr
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			if invokedLiteral(n) != nil {
				calls = append(calls, n)
			}
		case *ast.FuncLit:
			return false
		}
		return true
	})
	return calls
}

func directWritesInLiteral(parents map[ast.Node]ast.Node, writes []ast.Node, lit *ast.FuncLit) []ast.Node {
	var direct []ast.Node
	for _, write := range writes {
		if enclosingFuncLiteral(parents, write) == lit {
			direct = append(direct, write)
		}
	}
	return direct
}

func writesWithin(node ast.Node, writes []ast.Node) []ast.Node {
	var inside []ast.Node
	for _, write := range writes {
		if node.Pos() <= write.Pos() && write.End() <= node.End() {
			inside = append(inside, write)
		}
	}
	return inside
}

func (s *bindingSearch) invocationMustWrite(call *ast.CallExpr, writes []ast.Node, memo map[*ast.CallExpr]*bool) bool {
	if known := memo[call]; known != nil {
		return *known
	}
	result := false
	memo[call] = &result
	lit := invokedLiteral(call)
	if lit == nil || lit.Body == nil {
		return false
	}
	inside := writesWithin(lit.Body, writes)
	if len(inside) == 0 {
		return false
	}
	graph := flow.NewGraph(s.pass, lit)
	if graph == nil {
		return false
	}
	direct := directWritesInLiteral(s.parents, inside, lit)
	calls := directLiteralInvocations(lit)
	avoid := func(n ast.Node) bool {
		if slices.ContainsFunc(direct, func(write ast.Node) bool { return graph.SameNode(n, write) }) {
			return true
		}
		return slices.ContainsFunc(calls, func(nested *ast.CallExpr) bool {
			return graph.SameNode(n, nested) && s.invocationMustWrite(nested, writes, memo)
		})
	}
	result = !graph.CanExitAvoiding(avoid)
	return result
}

func (s *bindingSearch) interferenceProjections(graph *flow.Graph) ([]ast.Node, bool) {
	nodes, calls, ok := s.interferenceWriteNodes(graph)
	if !ok {
		return nil, false
	}
	memo := make(map[*ast.CallExpr]*bool)
	for _, call := range calls {
		if s.invocationMustWrite(call, s.interfering, memo) {
			nodes = append(nodes, call)
		}
	}
	return nodes, true
}

func (s *bindingSearch) interferenceWriteNodes(graph *flow.Graph) ([]ast.Node, []*ast.CallExpr, bool) {
	nodes := make([]ast.Node, 0, len(s.interfering))
	seen := make(map[*ast.CallExpr]bool)
	var calls []*ast.CallExpr
	for _, write := range s.interfering {
		lit := enclosingFuncLiteral(s.parents, write)
		if lit == nil || lit == graph.Root() {
			nodes = append(nodes, write)
			continue
		}
		call, ok := directInvocationProxy(s.parents, write).(*ast.CallExpr)
		if !ok || invokedLiteral(call) == nil {
			return nil, nil, false
		}
		if !seen[call] {
			seen[call] = true
			calls = append(calls, call)
		}
	}
	return nodes, calls, true
}

func loopWriteCanReenterLaunch(graph *flow.Graph, info *types.Info, parents map[ast.Node]ast.Node, write, site ast.Node) bool {
	loop := enclosingLoopStmt(parents, write)
	if loop == nil {
		return false
	}
	if empty, once := flow.RangeBounds(info, loop); empty || once {
		return false
	}
	if graph != nil && graph.Dominates(site, write) {
		return false
	}
	if !unconditionalWithinLoop(parents, write, loop) {
		return false
	}
	for cur := site; cur != nil; cur = parents[cur] {
		if cur == loop {
			return true
		}
	}
	return false
}

func unconditionalWithinLoop(parents map[ast.Node]ast.Node, node ast.Node, loop ast.Stmt) bool {
	for cur := node; cur != loop; {
		parent := parents[cur]
		if parent == nil {
			return false
		}
		if parent == loop {
			return true
		}
		if controlBoundary(parent) {
			return false
		}
		block, ok := parent.(*ast.BlockStmt)
		if ok && !unconditionalBlockPosition(block, cur) {
			return false
		}
		cur = parent
	}
	return true
}

func enclosingLoopStmt(parents map[ast.Node]ast.Node, node ast.Node) ast.Stmt {
	for cur := parents[node]; cur != nil; cur = parents[cur] {
		switch loop := cur.(type) {
		case *ast.ForStmt:
			return loop
		case *ast.RangeStmt:
			return loop
		case *ast.FuncDecl, *ast.FuncLit:
			return nil
		}
	}
	return nil
}

func (s *bindingSearch) bestCanBypassInterference() bool {
	graph := s.graph
	site := s.site
	if s.best != nil && s.outsideGraph(s.best.stmt) {
		if s.outerGraph == nil {
			return false
		}
		graph = s.outerGraph
		site = s.outerSite
	}
	if graph == nil || len(s.interfering) == 0 {
		return false
	}
	avoided, ok := s.interferenceProjections(graph)
	if !ok {
		return false
	}
	if slices.ContainsFunc(avoided, func(write ast.Node) bool { return loopWriteCanReenterLaunch(graph, s.info, s.parents, write, site) }) {
		return false
	}
	return graph.Reaches(s.best.stmt, site, func(n ast.Node) bool {
		return slices.ContainsFunc(avoided, func(write ast.Node) bool { return graph.SameNode(n, write) })
	})
}

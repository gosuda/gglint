package wgstate

import (
	"go/ast"
	"slices"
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

func unavoidableWriteProjection(parents map[ast.Node]ast.Node, write ast.Node) ast.Node {
	projection := write
	for {
		lit := enclosingFuncLiteral(parents, projection)
		if lit == nil {
			return projection
		}
		invocation, nested := synchronousInvocation(parents, projection)
		if invocation == nil {
			return nil
		}
		if !nested {
			return invocation
		}
		stmt := surroundingStatement(parents, invocation)
		stmtNode, ok := stmt.(ast.Stmt)
		if !ok || !unconditionalLiteralStatement(parents, stmtNode) {
			return nil
		}
		projection = invocation
	}
}

func writesCoverComplementaryBranches(parents map[ast.Node]ast.Node, writes []ast.Node) bool {
	seen := make(map[*ast.IfStmt]map[bool]bool)
	for _, write := range writes {
		stmt, thenBranch := controllingIfBranch(parents, write)
		if stmt == nil {
			continue
		}
		branches := seen[stmt]
		if branches == nil {
			branches = make(map[bool]bool)
			seen[stmt] = branches
		}
		branches[thenBranch] = true
		if branches[true] && branches[false] {
			return true
		}
	}
	return false
}

func controllingIfBranch(parents map[ast.Node]ast.Node, write ast.Node) (*ast.IfStmt, bool) {
	current := write
	for current != nil {
		branch, then, found := directIfBranch(parents, current)
		if found {
			return branch, then
		}
		lit := enclosingFuncLiteral(parents, current)
		if lit == nil {
			return nil, false
		}
		invocation, _ := synchronousInvocation(parents, current)
		if invocation == nil {
			return nil, false
		}
		current = invocation
	}
	return nil, false
}

func directIfBranch(parents map[ast.Node]ast.Node, node ast.Node) (*ast.IfStmt, bool, bool) {
	for cur, child := parents[node], node; cur != nil; cur, child = parents[cur], cur {
		if branch, then, found := ifBranchChild(cur, child); found {
			return branch, then, true
		}
		if branchSearchBoundary(cur) {
			return nil, false, false
		}
	}
	return nil, false, false
}

func ifBranchChild(cur, child ast.Node) (*ast.IfStmt, bool, bool) {
	branch, ok := cur.(*ast.IfStmt)
	if !ok {
		return nil, false, false
	}
	if branch.Body == child {
		return branch, true, true
	}
	if branch.Else == child {
		return branch, false, true
	}
	return nil, false, true
}

func branchSearchBoundary(cur ast.Node) bool {
	if controlBoundary(cur) {
		return true
	}
	switch cur.(type) {
	case *ast.FuncLit, *ast.FuncDecl:
		return true
	}
	return false
}

func loopWriteCanReenterLaunch(parents map[ast.Node]ast.Node, write, site ast.Node) bool {
	loop := enclosingLoopStmt(parents, write)
	if loop == nil {
		return false
	}
	for cur := site; cur != nil; cur = parents[cur] {
		if cur == loop {
			return true
		}
	}
	return false
}

func enclosingLoopStmt(parents map[ast.Node]ast.Node, node ast.Node) ast.Node {
	for cur := parents[node]; cur != nil; cur = parents[cur] {
		switch cur.(type) {
		case *ast.ForStmt, *ast.RangeStmt:
			return cur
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
	if writesCoverComplementaryBranches(s.parents, s.interfering) {
		return false
	}
	if slices.ContainsFunc(s.interfering, func(write ast.Node) bool { return loopWriteCanReenterLaunch(s.parents, write, site) }) {
		return false
	}
	avoided := unavoidableWriteProjections(s.parents, s.interfering)
	return graph.Reaches(s.best.stmt, site, func(n ast.Node) bool {
		return slices.ContainsFunc(avoided, func(write ast.Node) bool { return graph.SameNode(n, write) })
	})
}

func unavoidableWriteProjections(parents map[ast.Node]ast.Node, writes []ast.Node) []ast.Node {
	avoided := make([]ast.Node, 0, len(writes))
	for _, write := range writes {
		if projection := unavoidableWriteProjection(parents, write); projection != nil {
			avoided = append(avoided, projection)
		}
	}
	return avoided
}

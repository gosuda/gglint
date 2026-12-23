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
	return !slices.ContainsFunc(block.List[:index], func(stmt ast.Stmt) bool { return !simpleStraightLineStatement(stmt) })
}

func simpleStraightLineStatement(stmt ast.Stmt) bool {
	switch stmt.(type) {
	case *ast.AssignStmt, *ast.DeclStmt, *ast.ExprStmt, *ast.IncDecStmt, *ast.EmptyStmt:
		return !containsCall(stmt)
	}
	return false
}

func containsCall(node ast.Node) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		if _, ok := n.(*ast.CallExpr); ok {
			found = true
		}
		return !found
	})
	return found
}

func conditionallyInvokedWrite(parents map[ast.Node]ast.Node, write ast.Node) bool {
	invocation, _ := synchronousInvocation(parents, write)
	for invocation != nil {
		conditional, lit := conditionalInvocationBoundary(parents, invocation)
		if conditional {
			return true
		}
		if lit == nil {
			return false
		}
		invocation, _ = synchronousInvocation(parents, lit)
	}
	return false
}

func conditionalInvocationBoundary(parents map[ast.Node]ast.Node, invocation *ast.CallExpr) (bool, *ast.FuncLit) {
	for cur := parents[invocation]; cur != nil; cur = parents[cur] {
		if controlBoundary(cur) {
			return true, nil
		}
		switch fn := cur.(type) {
		case *ast.FuncDecl:
			return false, nil
		case *ast.FuncLit:
			return false, fn
		}
	}
	return false, nil
}

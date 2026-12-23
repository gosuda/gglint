package wgstate

import "go/ast"

func firstTransparentLiteralStatement(parents map[ast.Node]ast.Node, stmt ast.Stmt) bool {
	lit := enclosingFuncLiteral(parents, stmt)
	if lit == nil || lit.Body == nil {
		return false
	}
	for cur := ast.Node(stmt); cur != lit; {
		parent := parents[cur]
		switch parent.(type) {
		case *ast.FuncLit:
			return true
		case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt, *ast.CaseClause, *ast.CommClause, *ast.GoStmt, *ast.DeferStmt:
			return false
		}
		block, ok := parent.(*ast.BlockStmt)
		if !ok {
			cur = parent
			continue
		}
		if len(block.List) == 0 || block.List[0] != cur {
			return false
		}
		cur = parent
	}
	return true
}

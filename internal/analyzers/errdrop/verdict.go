package errdrop

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/ast/inspector"
	"golang.org/x/tools/go/types/typeutil"
)

func checkVerdictLists(pass *analysis.Pass, fn inspector.Cursor, f facts, hash *types.Interface, reported map[token.Pos]bool) {
	sig := fnSignature(pass, fn)
	if sig == nil || sig.Results() == nil || sig.Results().Len() == 0 {
		return
	}
	if !isError(sig.Results().At(sig.Results().Len() - 1).Type()) {
		return
	}
	memo := &verdictMemo{fn: fn}
	for cur := range fn.Preorder((*ast.BlockStmt)(nil), (*ast.CaseClause)(nil), (*ast.CommClause)(nil)) {
		if owner(cur) != fn {
			continue
		}
		list := verdictListOf(cur)
		if len(list) < 2 {
			continue
		}
		checkVerdictPairs(pass, memo, list, f, hash, reported)
	}
}

func verdictListOf(cur inspector.Cursor) []ast.Stmt {
	switch n := cur.Node().(type) {
	case *ast.BlockStmt:
		return n.List
	case *ast.CaseClause:
		return n.Body
	case *ast.CommClause:
		return n.Body
	}
	return nil
}

type verdictPair struct {
	list []ast.Stmt
	idx  int
}

func checkVerdictPairs(pass *analysis.Pass, memo *verdictMemo, list []ast.Stmt, f facts, hash *types.Interface, reported map[token.Pos]bool) {
	for i := range len(list) - 1 {
		call, ok := verdictPairCall(pass, memo, verdictPair{list: list, idx: i}, f, hash, reported)
		if !ok {
			continue
		}
		callee := types.ExprString(call.Fun)
		pass.Reportf(call.Pos(), "the error of %s is dropped and the next statement returns nil, so the caller is told this step succeeded: return the error, or write %s to state that the step is best effort", callee, discardAssignment(pass.TypesInfo, call))
	}
}

func verdictPairCall(pass *analysis.Pass, memo *verdictMemo, p verdictPair, f facts, hash *types.Interface, reported map[token.Pos]bool) (*ast.CallExpr, bool) {
	es, ok := p.list[p.idx].(*ast.ExprStmt)
	if !ok {
		return nil, false
	}
	call := callOf(es.X)
	if call == nil || !isRealCall(pass.TypesInfo, call) {
		return nil, false
	}
	if verdictSuppressed(pass, memo, call, f, hash, reported) {
		return nil, false
	}
	if !verdictNextReturnsNil(pass, p.list[p.idx+1]) {
		return nil, false
	}
	return call, true
}

func verdictSuppressed(pass *analysis.Pass, memo *verdictMemo, call *ast.CallExpr, f facts, hash *types.Interface, reported map[token.Pos]bool) bool {
	if isCloseMethod(pass.TypesInfo, call) || forwardsClose(pass, call, f.decls) {
		return true
	}
	if !dropsError(pass.TypesInfo, call) {
		return true
	}
	if reported[call.Pos()] {
		return true
	}
	if isExempt(pass, call, f, hash) {
		return true
	}
	if isStickyCall(pass, call, f.sticky) {
		return true
	}
	return memo.checkedRead(pass, call)
}

func isStickyCall(pass *analysis.Pass, call *ast.CallExpr, stickySet map[*types.Func]bool) bool {
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	if !ok || fn == nil {
		return false
	}
	origin := originOf(fn)
	if stickySet[origin] {
		return true
	}
	var found sticky
	return pass.ImportObjectFact(origin, &found)
}

func verdictNextReturnsNil(pass *analysis.Pass, stmt ast.Stmt) bool {
	ret, ok := stmt.(*ast.ReturnStmt)
	if !ok || len(ret.Results) == 0 {
		return false
	}
	return isNilIdent(pass.TypesInfo, ret.Results[len(ret.Results)-1])
}

func isCloseMethod(info *types.Info, call *ast.CallExpr) bool {
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != closeMethodName {
		return false
	}
	if id, ok := ast.Unparen(sel.X).(*ast.Ident); ok {
		if _, ok := info.ObjectOf(id).(*types.PkgName); ok {
			return false
		}
	}
	return true
}

func forwardsClose(pass *analysis.Pass, call *ast.CallExpr, decls map[*types.Func]*ast.FuncDecl) bool {
	fd := calleeDecl(pass, call, decls)
	if fd == nil {
		return false
	}
	list := fd.Body.List
	if len(list) == 0 || !closeTail(pass, list[len(list)-1]) {
		return false
	}
	return guardsOnly(pass, list[:len(list)-1])
}

func guardsOnly(pass *analysis.Pass, list []ast.Stmt) bool {
	for _, stmt := range list {
		cond, ok := guardReturnNil(pass, stmt)
		if !ok || hasCall(cond) {
			return false
		}
	}
	return true
}

func guardReturnNil(pass *analysis.Pass, stmt ast.Stmt) (ast.Expr, bool) {
	branch, ok := stmt.(*ast.IfStmt)
	if !ok || branch.Else != nil || branch.Init != nil {
		return nil, false
	}
	if len(branch.Body.List) != 1 {
		return nil, false
	}
	ret, ok := branch.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 || !isNilIdent(pass.TypesInfo, ret.Results[0]) {
		return nil, false
	}
	return branch.Cond, true
}

func closeTail(pass *analysis.Pass, stmt ast.Stmt) bool {
	ret, ok := stmt.(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	call := callOf(ast.Unparen(ret.Results[0]))
	if call == nil || !isRealCall(pass.TypesInfo, call) {
		return false
	}
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != closeMethodName {
		return false
	}
	if id, ok := ast.Unparen(sel.X).(*ast.Ident); ok {
		if _, ok := pass.TypesInfo.ObjectOf(id).(*types.PkgName); ok {
			return false
		}
	}
	return true
}

func hasCall(n ast.Node) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if _, ok := n.(*ast.CallExpr); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

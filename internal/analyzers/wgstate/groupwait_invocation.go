package wgstate

import (
	"go/ast"
	"go/constant"
	"go/token"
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

type invocationWriteProof struct {
	mustWrite     bool
	bypassReturns []ast.Node
}

func (s *bindingSearch) invocationMustWrite(call *ast.CallExpr, writes []ast.Node, memo map[*ast.CallExpr]*invocationWriteProof) bool {
	return s.invocationWriteProof(call, writes, memo).mustWrite
}

func (s *bindingSearch) invocationWriteProof(call *ast.CallExpr, writes []ast.Node, memo map[*ast.CallExpr]*invocationWriteProof) *invocationWriteProof {
	if known := memo[call]; known != nil {
		return known
	}
	proof := &invocationWriteProof{}
	memo[call] = proof
	lit := invokedLiteral(call)
	if lit == nil || lit.Body == nil {
		return proof
	}
	inside := writesWithin(lit.Body, writes)
	if len(inside) == 0 {
		return proof
	}
	graph := flow.NewGraph(s.pass, lit)
	if graph == nil {
		return proof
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
	proof.bypassReturns = graph.ReturnsAvoiding(avoid)
	proof.mustWrite = len(proof.bypassReturns) == 0
	return proof
}

func invocationResultUsed(parents map[ast.Node]ast.Node, call *ast.CallExpr) bool {
	stmt := surroundingStatement(parents, call)
	expr, ok := stmt.(*ast.ExprStmt)
	return !ok || expr.X != call
}

func (s *bindingSearch) interferenceProjections(graph *flow.Graph) ([]ast.Node, bool) {
	nodes, calls, ok := s.interferenceWriteNodes(graph)
	if !ok {
		return nil, false
	}
	memo := make(map[*ast.CallExpr]*invocationWriteProof)
	for _, call := range calls {
		proof := s.invocationWriteProof(call, s.interfering, memo)
		blocks, uncertain := s.invocationBlocksLaunch(graph, call, proof)
		if uncertain {
			return nil, false
		}
		if blocks {
			nodes = append(nodes, call)
		}
	}
	return nodes, true
}

func (s *bindingSearch) invocationBlocksLaunch(graph *flow.Graph, call *ast.CallExpr, proof *invocationWriteProof) (blocks, uncertain bool) {
	if proof.mustWrite {
		return true, false
	}
	if !invocationResultUsed(s.parents, call) {
		return false, false
	}
	branch, _, _ := controllingResultIf(s.parents, call)
	if branch == nil {
		return false, false
	}
	permits, connected := s.bypassCanReachLaunch(graph, call, proof)
	if !connected {
		return false, true
	}
	return !permits, false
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

func conditionCallPolarity(cond ast.Expr, call *ast.CallExpr) (positive, ok bool) {
	negative := false
	for {
		unary, isUnary := ast.Unparen(cond).(*ast.UnaryExpr)
		if !isUnary || unary.Op != token.NOT {
			break
		}
		negative = !negative
		cond = unary.X
	}
	if ast.Unparen(cond) != ast.Expr(call) {
		return false, false
	}
	return !negative, true
}

func resultValuePermittingLaunch(graph *flow.Graph, parents map[ast.Node]ast.Node, call *ast.CallExpr, site ast.Node) (value, ok bool) {
	branch, positive, ok := controllingResultIf(parents, call)
	if !ok {
		return false, false
	}
	requiredCondition, ok := requiredConditionForLaunch(graph, branch, site)
	if !ok {
		return false, false
	}
	return requiredCondition == positive, true
}

func controllingResultIf(parents map[ast.Node]ast.Node, call *ast.CallExpr) (*ast.IfStmt, bool, bool) {
	for cur := ast.Node(call); cur != nil; cur = parents[cur] {
		parent := parents[cur]
		branch, ok := parent.(*ast.IfStmt)
		if !ok {
			continue
		}
		if nodeContains(branch.Cond, cur) {
			positive, exact := conditionCallPolarity(branch.Cond, call)
			return branch, positive, exact
		}
		return nil, false, false
	}
	return nil, false, false
}

func requiredConditionForLaunch(graph *flow.Graph, branch *ast.IfStmt, site ast.Node) (required, ok bool) {
	if nodeContains(branch.Body, site) {
		return true, true
	}
	if nodeContains(branch.Else, site) {
		return false, true
	}
	thenReaches := branchCanReach(graph, branch.Body, site)
	elseReaches := branchCanReach(graph, branch.Else, site)
	if !thenReaches && elseReaches {
		return false, true
	}
	if thenReaches && !elseReaches {
		return true, true
	}
	return false, false
}

func branchCanReach(graph *flow.Graph, node, site ast.Node) bool {
	if node == nil {
		return true
	}
	if block, ok := node.(*ast.BlockStmt); ok && len(block.List) == 0 {
		return true
	}
	return graph != nil && graph.Reaches(node, site, nil)
}

func (s *bindingSearch) bypassCanReachLaunch(graph *flow.Graph, call *ast.CallExpr, proof *invocationWriteProof) (permits, connected bool) {
	required, ok := resultValuePermittingLaunch(graph, s.parents, call, s.launchSite(graph))
	if !ok {
		return false, false
	}
	for _, node := range proof.bypassReturns {
		value, ok := constantReturnBool(s.info, node)
		if !ok {
			return false, false
		}
		if value == required {
			return true, true
		}
	}
	return false, true
}

func (s *bindingSearch) launchSite(graph *flow.Graph) ast.Node {
	if graph == s.outerGraph {
		return s.outerSite
	}
	return s.site
}

func constantReturnBool(info *types.Info, node ast.Node) (value, ok bool) {
	ret, isReturn := node.(*ast.ReturnStmt)
	if !isReturn || len(ret.Results) != 1 {
		return false, false
	}
	constantValue := info.Types[ret.Results[0]].Value
	if constantValue == nil || constantValue.Kind() != constant.Bool {
		return false, false
	}
	return constant.BoolVal(constantValue), true
}

func writeSetUpIterationBeforeLaunch(info *types.Info, parents map[ast.Node]ast.Node, write ast.Node, loop ast.Stmt) bool {
	branch, thenBranch := controllingLoopIf(parents, write, loop)
	if branch == nil || !setupBranchIsLoopEntryGuard(loop, branch) {
		return false
	}
	taken, ok := firstIterationBranchTaken(info, loop, branch)
	if !ok || taken != thenBranch {
		return false
	}
	block := branch.Body
	if !thenBranch {
		elseBlock, ok := branch.Else.(*ast.BlockStmt)
		if !ok {
			return false
		}
		block = elseBlock
	}
	if block == nil {
		return false
	}
	return topLevelWriteFollowedByIterationExit(block, write)
}

func setupBranchIsLoopEntryGuard(loop ast.Stmt, branch *ast.IfStmt) bool {
	forLoop, ok := loop.(*ast.ForStmt)
	if !ok || forLoop.Body == nil {
		return false
	}
	index := slices.Index(forLoop.Body.List, ast.Stmt(branch))
	if index < 0 {
		return false
	}
	return !slices.ContainsFunc(forLoop.Body.List[:index], func(stmt ast.Stmt) bool {
		return controlBoundary(stmt) || containsControlExit(stmt)
	})
}

func controllingLoopIf(parents map[ast.Node]ast.Node, write ast.Node, loop ast.Stmt) (*ast.IfStmt, bool) {
	for cur := write; cur != nil && cur != loop; cur = parents[cur] {
		parent := parents[cur]
		branch, ok := parent.(*ast.IfStmt)
		if !ok {
			continue
		}
		if nodeContains(branch.Body, cur) {
			return branch, true
		}
		if nodeContains(branch.Else, cur) {
			return branch, false
		}
	}
	return nil, false
}

func nodeContains(root, node ast.Node) bool {
	return root != nil && root.Pos() <= node.Pos() && node.End() <= root.End()
}

func firstIterationBranchTaken(info *types.Info, loop ast.Stmt, branch *ast.IfStmt) (taken, ok bool) {
	obj, start, ok := loopCounter(info, loop)
	if !ok {
		return false, false
	}
	return constantComparison(info, branch.Cond, obj, start)
}

func loopCounter(info *types.Info, loop ast.Stmt) (types.Object, int64, bool) {
	forLoop, ok := loop.(*ast.ForStmt)
	if !ok || forLoop.Init == nil || forLoop.Post == nil {
		return nil, 0, false
	}
	obj, start, ok := loopCounterInit(info, forLoop.Init)
	if !ok || !unitPostIncrement(info, forLoop.Post, obj) || loopCounterReassigned(info, forLoop.Body, obj) {
		return nil, 0, false
	}
	return obj, start, true
}

func loopCounterInit(info *types.Info, initStmt ast.Stmt) (types.Object, int64, bool) {
	init, ok := initStmt.(*ast.AssignStmt)
	if !ok || len(init.Lhs) != 1 || len(init.Rhs) != 1 {
		return nil, 0, false
	}
	ident, ok := ast.Unparen(init.Lhs[0]).(*ast.Ident)
	if !ok {
		return nil, 0, false
	}
	obj := info.Defs[ident]
	if obj == nil {
		obj = info.Uses[ident]
	}
	start, ok := constantInt(info, init.Rhs[0])
	if obj == nil || !ok {
		return nil, 0, false
	}
	return obj, start, true
}

func unitPostIncrement(info *types.Info, post ast.Stmt, obj types.Object) bool {
	inc, ok := post.(*ast.IncDecStmt)
	if !ok || inc.Tok != token.INC {
		return false
	}
	ident, ok := ast.Unparen(inc.X).(*ast.Ident)
	return ok && info.Uses[ident] == obj
}

func loopCounterReassigned(info *types.Info, body *ast.BlockStmt, obj types.Object) bool {
	reassigned := false
	ast.Inspect(body, func(n ast.Node) bool {
		if reassigned {
			return false
		}
		switch n := n.(type) {
		case *ast.AssignStmt:
			if assignmentTouches(info, n, obj) {
				reassigned = true
			}
		case *ast.IncDecStmt:
			if ident, ok := ast.Unparen(n.X).(*ast.Ident); ok && info.Uses[ident] == obj {
				reassigned = true
			}
		}
		return !reassigned
	})
	return reassigned
}

var comparisonOutcomes = map[token.Token][3]bool{
	token.EQL: {false, true, false},
	token.NEQ: {true, false, true},
	token.LSS: {true, false, false},
	token.LEQ: {true, true, false},
	token.GTR: {false, false, true},
	token.GEQ: {false, true, true},
}

func constantComparison(info *types.Info, cond ast.Expr, obj types.Object, start int64) (taken, ok bool) {
	binary, ok := ast.Unparen(cond).(*ast.BinaryExpr)
	if !ok {
		return false, false
	}
	value, flip, ok := comparisonCounterAndConstant(info, binary, obj)
	if !ok {
		return false, false
	}
	op := binary.Op
	if flip {
		op = flippedComparison(op)
	}
	outcomes, ok := comparisonOutcomes[op]
	if !ok {
		return false, false
	}
	cmp := 1
	if start < value {
		cmp = 0
	} else if start > value {
		cmp = 2
	}
	return outcomes[cmp], true
}

func comparisonCounterAndConstant(info *types.Info, binary *ast.BinaryExpr, obj types.Object) (value int64, flip, ok bool) {
	if ident, isIdent := ast.Unparen(binary.X).(*ast.Ident); isIdent && info.Uses[ident] == obj {
		value, ok := constantInt(info, binary.Y)
		return value, false, ok
	}
	if ident, isIdent := ast.Unparen(binary.Y).(*ast.Ident); isIdent && info.Uses[ident] == obj {
		value, ok := constantInt(info, binary.X)
		return value, true, ok
	}
	return 0, false, false
}

var flippedComparisons = map[token.Token]token.Token{
	token.LSS: token.GTR,
	token.LEQ: token.GEQ,
	token.GTR: token.LSS,
	token.GEQ: token.LEQ,
}

func flippedComparison(op token.Token) token.Token {
	flipped, ok := flippedComparisons[op]
	if !ok {
		return op
	}
	return flipped
}

func topLevelWriteFollowedByIterationExit(block *ast.BlockStmt, write ast.Node) bool {
	stmt, ok := write.(ast.Stmt)
	if !ok {
		return false
	}
	index := slices.Index(block.List, stmt)
	if index < 0 {
		return false
	}
	return slices.ContainsFunc(block.List[index+1:], func(stmt ast.Stmt) bool {
		branch, isBranch := stmt.(*ast.BranchStmt)
		if isBranch {
			return branch.Tok == token.CONTINUE
		}
		_, isReturn := stmt.(*ast.ReturnStmt)
		return isReturn
	})
}

func loopWriteCanReenterLaunch(graph *flow.Graph, info *types.Info, parents map[ast.Node]ast.Node, write, site ast.Node) bool {
	loop := enclosingLoopStmt(parents, write)
	if loop == nil || loopWriteCannotReenter(graph, info, write, site, loop) {
		return false
	}
	if !unconditionalWithinLoop(parents, write, loop) && !writeSetUpIterationBeforeLaunch(info, parents, write, loop) {
		return false
	}
	for cur := site; cur != nil; cur = parents[cur] {
		if cur == loop {
			return true
		}
	}
	return false
}

func loopWriteCannotReenter(graph *flow.Graph, info *types.Info, write, site ast.Node, loop ast.Stmt) bool {
	if empty, once := flow.RangeBounds(info, loop); empty || once {
		return true
	}
	return graph != nil && graph.Dominates(site, write)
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

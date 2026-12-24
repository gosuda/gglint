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
			continue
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
	targets, control := s.invocationResultControl(call)
	switch control {
	case resultUncontrolled:
		return false, false
	case resultUncertain:
		return false, true
	case resultExact:
	}
	guards, uncertain := restrictiveResultGuards(graph, targets, s.launchSite(graph))
	if uncertain {
		return false, true
	}
	if len(guards) == 0 {
		return false, false
	}
	permits, unknown := s.bypassCanReachLaunch(guards, proof)
	if unknown {
		return false, true
	}
	return !permits, false
}

type resultControl int

const (
	resultUncontrolled resultControl = iota
	resultExact
	resultUncertain
)

type resultControlTarget struct {
	branch   *ast.IfStmt
	positive bool
}

func (s *bindingSearch) invocationResultControl(call *ast.CallExpr) ([]resultControlTarget, resultControl) {
	branch, positive, exact := controllingResultIf(s.parents, call)
	if branch != nil {
		if exact {
			return []resultControlTarget{{branch: branch, positive: positive}}, resultExact
		}
		return nil, resultUncertain
	}
	obj, discarded, ok := invocationResultBinding(s.info, s.parents, call)
	if !ok {
		return nil, resultUncertain
	}
	if discarded {
		return nil, resultUncontrolled
	}
	return s.savedResultControl(call, obj)
}

func invocationResultBinding(info *types.Info, parents map[ast.Node]ast.Node, call *ast.CallExpr) (types.Object, bool, bool) {
	stmt := surroundingStatement(parents, call)
	switch stmt := stmt.(type) {
	case *ast.ExprStmt:
		if ast.Unparen(stmt.X) == ast.Expr(call) {
			return nil, true, true
		}
	case *ast.AssignStmt:
		return assignmentResultBinding(info, stmt, call)
	case *ast.ValueSpec:
		return valueSpecResultBinding(info, stmt, call)
	case *ast.GenDecl:
		return genDeclResultBinding(info, stmt, call)
	case *ast.DeclStmt:
		if decl, ok := stmt.Decl.(*ast.GenDecl); ok {
			return genDeclResultBinding(info, decl, call)
		}
	}
	return nil, false, false
}

func genDeclResultBinding(info *types.Info, decl *ast.GenDecl, call *ast.CallExpr) (types.Object, bool, bool) {
	for _, spec := range decl.Specs {
		values, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		obj, discarded, found := valueSpecResultBinding(info, values, call)
		if found {
			return obj, discarded, true
		}
	}
	return nil, false, false
}

func assignmentResultBinding(info *types.Info, stmt *ast.AssignStmt, call *ast.CallExpr) (types.Object, bool, bool) {
	if len(stmt.Lhs) != len(stmt.Rhs) {
		return nil, false, false
	}
	for index, rhs := range stmt.Rhs {
		if ast.Unparen(rhs) != ast.Expr(call) {
			continue
		}
		return resultTargetBinding(info, stmt.Lhs[index])
	}
	return nil, false, false
}

func valueSpecResultBinding(info *types.Info, stmt *ast.ValueSpec, call *ast.CallExpr) (types.Object, bool, bool) {
	if len(stmt.Names) != len(stmt.Values) {
		return nil, false, false
	}
	for index, rhs := range stmt.Values {
		if ast.Unparen(rhs) == ast.Expr(call) {
			return resultTargetBinding(info, stmt.Names[index])
		}
	}
	return nil, false, false
}

func resultTargetBinding(info *types.Info, target ast.Expr) (types.Object, bool, bool) {
	id, ok := ast.Unparen(target).(*ast.Ident)
	if !ok {
		return nil, false, false
	}
	if id.Name == "_" {
		return nil, true, true
	}
	obj := info.Uses[id]
	if obj == nil {
		obj = info.Defs[id]
	}
	if obj == nil {
		return nil, false, false
	}
	return obj, false, true
}

func (s *bindingSearch) savedResultControl(call *ast.CallExpr, obj types.Object) ([]resultControlTarget, resultControl) {
	var binding *ast.AssignStmt
	if assign, ok := surroundingStatement(s.parents, call).(*ast.AssignStmt); ok {
		binding = assign
	}
	if objectReassignedExcept(s.info, s.pass.Files, obj, binding) {
		return nil, resultUncertain
	}
	owner := enclosingFunction(s.parents, call)
	if owner == nil {
		return nil, resultUncertain
	}
	uses := objectUses(s.info, owner, obj)
	if len(uses) == 0 {
		return nil, resultUncontrolled
	}
	var targets []resultControlTarget
	for _, use := range uses {
		if addressTakenUse(s.parents, use) {
			return nil, resultUncertain
		}
		branch, positive, control := s.resultUseControl(use, obj)
		if control == resultExact {
			targets = append(targets, resultControlTarget{branch: branch, positive: positive})
		}
	}
	if len(targets) == 0 {
		return nil, resultUncontrolled
	}
	return targets, resultExact
}

func objectUses(info *types.Info, owner ast.Node, obj types.Object) []*ast.Ident {
	var uses []*ast.Ident
	ast.Inspect(owner, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if ok && info.Uses[id] == obj {
			uses = append(uses, id)
		}
		return true
	})
	return uses
}

func addressTakenUse(parents map[ast.Node]ast.Node, use *ast.Ident) bool {
	unary, ok := parents[use].(*ast.UnaryExpr)
	return ok && unary.Op == token.AND && ast.Unparen(unary.X) == ast.Expr(use)
}

func (s *bindingSearch) resultUseControl(use *ast.Ident, obj types.Object) (*ast.IfStmt, bool, resultControl) {
	for cur := ast.Node(use); cur != nil; cur = s.parents[cur] {
		branch, ok := s.parents[cur].(*ast.IfStmt)
		if !ok {
			continue
		}
		if !nodeContains(branch.Cond, cur) {
			return nil, false, resultUncertain
		}
		positive, exact := conditionObjectPolarity(branch.Cond, s.info, obj)
		if !exact {
			return nil, false, resultUncertain
		}
		return branch, positive, resultExact
	}
	return nil, false, resultUncertain
}

func conditionObjectPolarity(cond ast.Expr, info *types.Info, obj types.Object) (positive, ok bool) {
	negative := false
	for {
		unary, isUnary := ast.Unparen(cond).(*ast.UnaryExpr)
		if !isUnary || unary.Op != token.NOT {
			break
		}
		negative = !negative
		cond = unary.X
	}
	id, isIdent := ast.Unparen(cond).(*ast.Ident)
	if !isIdent || info.Uses[id] != obj {
		return false, false
	}
	return !negative, true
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

func resultValuePermittingLaunch(graph *flow.Graph, branch *ast.IfStmt, positive bool, site ast.Node) (value, restrictive, ok bool) {
	requiredCondition, restrictive, ok := requiredConditionForLaunch(graph, branch, site)
	if !ok || !restrictive {
		return false, restrictive, ok
	}
	return requiredCondition == positive, true, true
}

func restrictiveResultGuards(graph *flow.Graph, targets []resultControlTarget, site ast.Node) (guards []bool, uncertain bool) {
	if graph == nil {
		return nil, len(targets) > 0
	}
	for _, target := range targets {
		if !graph.Dominates(target.branch, site) {
			continue
		}
		required, restrictive, ok := resultValuePermittingLaunch(graph, target.branch, target.positive, site)
		if !ok {
			return nil, true
		}
		if restrictive {
			guards = append(guards, required)
		}
	}
	return guards, false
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

func requiredConditionForLaunch(graph *flow.Graph, branch *ast.IfStmt, site ast.Node) (required, restrictive, ok bool) {
	if nodeContains(branch.Body, site) {
		return true, true, true
	}
	if nodeContains(branch.Else, site) {
		return false, true, true
	}
	thenReaches := branchCanReach(graph, branch.Body, site)
	elseReaches := branchCanReach(graph, branch.Else, site)
	if !thenReaches && elseReaches {
		return false, true, true
	}
	if thenReaches && !elseReaches {
		return true, true, true
	}
	return false, false, thenReaches && elseReaches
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

func (s *bindingSearch) bypassCanReachLaunch(guards []bool, proof *invocationWriteProof) (permits, unknown bool) {
	for _, node := range proof.bypassReturns {
		value, ok := constantReturnBool(s.info, node)
		if !ok {
			return false, true
		}
		if !returnExcludedByGuards(guards, value) {
			return true, false
		}
	}
	return false, false
}

func returnExcludedByGuards(guards []bool, value bool) bool {
	for _, required := range guards {
		if value != required {
			return true
		}
	}
	return false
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
	if branch == nil || !setupBranchIsLoopEntryGuard(parents, loop, branch) {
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

func setupBranchIsLoopEntryGuard(parents map[ast.Node]ast.Node, loop ast.Stmt, branch *ast.IfStmt) bool {
	forLoop, ok := loop.(*ast.ForStmt)
	if !ok || forLoop.Body == nil {
		return false
	}
	for cur := ast.Node(branch); cur != nil; {
		block, ok := parents[cur].(*ast.BlockStmt)
		if !ok {
			return false
		}
		stmt, ok := cur.(ast.Stmt)
		if !ok || !setupReachedAfterBlockPrefix(parents, block, stmt, loop) {
			return false
		}
		if block == forLoop.Body {
			return true
		}
		cur = block
	}
	return false
}

func setupReachedAfterBlockPrefix(parents map[ast.Node]ast.Node, block *ast.BlockStmt, stmt, loop ast.Stmt) bool {
	index := slices.Index(block.List, stmt)
	if index < 0 {
		return false
	}
	return !slices.ContainsFunc(block.List[:index], func(stmt ast.Stmt) bool {
		return statementCanSkipIteration(parents, stmt, loop)
	})
}

func statementCanSkipIteration(parents map[ast.Node]ast.Node, stmt, loop ast.Stmt) bool {
	skips := false
	ast.Inspect(stmt, func(n ast.Node) bool {
		if skips {
			return false
		}
		if _, nested := n.(*ast.FuncLit); nested && n != stmt {
			return false
		}
		branch, ok := n.(*ast.BranchStmt)
		if ok && branchCanSkipIteration(parents, branch, loop) {
			skips = true
		}
		return !skips
	})
	return skips
}

func branchCanSkipIteration(parents map[ast.Node]ast.Node, branch *ast.BranchStmt, loop ast.Stmt) bool {
	if branch.Tok == token.CONTINUE {
		if branch.Label == nil {
			return nearestLoop(parents, branch) == loop
		}
		return labeledContinueTargets(parents, branch, loop)
	}
	if branch.Tok == token.BREAK {
		return branch.Label != nil
	}
	return branch.Tok == token.GOTO
}

func nearestLoop(parents map[ast.Node]ast.Node, node ast.Node) ast.Stmt {
	for cur := parents[node]; cur != nil; cur = parents[cur] {
		switch stmt := cur.(type) {
		case *ast.ForStmt:
			return stmt
		case *ast.RangeStmt:
			return stmt
		}
	}
	return nil
}

func labeledContinueTargets(parents map[ast.Node]ast.Node, branch *ast.BranchStmt, loop ast.Stmt) bool {
	for cur := parents[branch]; cur != nil; cur = parents[cur] {
		labeled, ok := cur.(*ast.LabeledStmt)
		if ok && labeled.Label.Name == branch.Label.Name {
			return labeled.Stmt == loop
		}
	}
	return false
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

func rangeTargetWrites(info *types.Info, target ast.Expr, obj types.Object) bool {
	if target == nil {
		return false
	}
	ident, ok := ast.Unparen(target).(*ast.Ident)
	if !ok {
		return true
	}
	return info.Uses[ident] == obj || info.Defs[ident] == obj
}

func loopCounterReassigned(info *types.Info, body *ast.BlockStmt, obj types.Object) bool {
	reassigned := false
	ast.Inspect(body, func(n ast.Node) bool {
		if reassigned {
			return false
		}
		reassigned = nodeWritesObject(info, n, obj)
		return !reassigned
	})
	return reassigned
}

func nodeWritesObject(info *types.Info, node ast.Node, obj types.Object) bool {
	switch node := node.(type) {
	case *ast.AssignStmt:
		return assignmentTouches(info, node, obj)
	case *ast.RangeStmt:
		return rangeTargetWrites(info, node.Key, obj) || rangeTargetWrites(info, node.Value, obj)
	case *ast.IncDecStmt:
		ident, ok := ast.Unparen(node.X).(*ast.Ident)
		return ok && info.Uses[ident] == obj
	}
	return false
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

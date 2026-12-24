package wgstate

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"

	"github.com/gosuda/gglint/internal/flow"
)

func (s *bindingSearch) invocationBlocksLaunch(graph *flow.Graph, call *ast.CallExpr, proof *invocationWriteProof) (blocks, uncertain bool) {
	if proof.mustWrite {
		return true, false
	}
	targets, control := s.invocationResultControl(call)
	if control == resultUncontrolled || control == resultUnconstrained {
		return false, false
	}
	if control == resultUncertain || graph == nil {
		return false, true
	}
	return s.bypassesCannotLaunch(graph, call, targets, proof)
}

func (s *bindingSearch) bypassesCannotLaunch(graph *flow.Graph, call *ast.CallExpr, targets []resultControlTarget, proof *invocationWriteProof) (blocks, uncertain bool) {
	site := s.launchSite(graph)
	unknownCanLaunch := false
	for _, node := range proof.bypassReturns {
		permits, unknown := s.bypassReturnCanLaunch(graph, call, targets, site, node)
		if permits {
			return false, false
		}
		unknownCanLaunch = unknownCanLaunch || unknown
	}
	if unknownCanLaunch {
		return false, true
	}
	return true, false
}

func (s *bindingSearch) bypassReturnCanLaunch(graph *flow.Graph, call *ast.CallExpr, targets []resultControlTarget, site, node ast.Node) (permits, unknown bool) {
	value, ok := constantReturnBool(s.info, node)
	if ok {
		return s.resultCanReachLaunch(graph, call, targets, site, value), false
	}
	falseReaches := s.resultCanReachLaunch(graph, call, targets, site, false)
	trueReaches := s.resultCanReachLaunch(graph, call, targets, site, true)
	if falseReaches && trueReaches {
		return true, false
	}
	if !falseReaches && !trueReaches {
		return false, false
	}
	return false, true
}

type resultControl int

const (
	resultUncontrolled resultControl = iota
	resultExact
	resultUncertain
	resultUnconstrained
)

type resultControlTarget struct {
	branch *ast.IfStmt
	call   *ast.CallExpr
	obj    types.Object
}

func (s *bindingSearch) invocationResultControl(call *ast.CallExpr) ([]resultControlTarget, resultControl) {
	branch, exact := controllingResultIf(s.pass.TypesInfo, s.parents, call)
	if branch != nil {
		if exact {
			return []resultControlTarget{{branch: branch, call: call}}, resultExact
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
		return nil, resultUnconstrained
	}
	owner := enclosingFunction(s.parents, call)
	if owner == nil {
		return nil, resultUncertain
	}
	uses := objectUses(s.info, owner, obj)
	if len(uses) == 0 {
		return nil, resultUncontrolled
	}
	return s.resultControlTargets(uses, obj)
}

func (s *bindingSearch) resultControlTargets(uses []*ast.Ident, obj types.Object) ([]resultControlTarget, resultControl) {
	var targets []resultControlTarget
	unsupported := false
	for _, use := range uses {
		if addressTakenUse(s.parents, use) {
			return nil, resultUnconstrained
		}
		if s.plainPrintRead(use) {
			continue
		}
		branch, control := s.resultUseControl(use, obj)
		switch control {
		case resultExact:
			targets = append(targets, resultControlTarget{branch: branch, obj: obj})
		case resultUncertain:
			unsupported = true
		case resultUncontrolled, resultUnconstrained:
		}
	}
	if len(targets) != 0 {
		return targets, resultExact
	}
	if unsupported {
		return nil, resultUncertain
	}
	return nil, resultUncontrolled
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

var simplePrintBinaryOps = map[token.Token]bool{
	token.LAND: true,
	token.LOR:  true,
	token.EQL:  true,
	token.NEQ:  true,
}

func simplePrintRead(expr ast.Expr, use *ast.Ident) (reads, simple bool) {
	switch expr := ast.Unparen(expr).(type) {
	case *ast.Ident:
		return expr == use, true
	case *ast.BasicLit:
		return false, true
	case *ast.UnaryExpr:
		return simplePrintUnaryRead(expr, use)
	case *ast.BinaryExpr:
		return simplePrintBinaryRead(expr, use)
	}
	return false, false
}

func simplePrintUnaryRead(expr *ast.UnaryExpr, use *ast.Ident) (reads, simple bool) {
	if expr.Op != token.NOT {
		return false, false
	}
	return simplePrintRead(expr.X, use)
}

func simplePrintBinaryRead(expr *ast.BinaryExpr, use *ast.Ident) (reads, simple bool) {
	if !simplePrintBinaryOps[expr.Op] {
		return false, false
	}
	leftReads, leftSimple := simplePrintRead(expr.X, use)
	rightReads, rightSimple := simplePrintRead(expr.Y, use)
	return leftReads || rightReads, leftSimple && rightSimple
}

func (s *bindingSearch) plainPrintRead(use *ast.Ident) bool {
	stmt, ok := surroundingStatement(s.parents, use).(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := ast.Unparen(stmt.X).(*ast.CallExpr)
	if !ok || !simplePrintCallRead(call, use) {
		return false
	}
	return s.builtinPrintCall(call)
}

func simplePrintCallRead(call *ast.CallExpr, use *ast.Ident) bool {
	for _, arg := range call.Args {
		reads, simple := simplePrintRead(arg, use)
		if reads && simple {
			return true
		}
	}
	return false
}

func (s *bindingSearch) builtinPrintCall(call *ast.CallExpr) bool {
	ident, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok || (ident.Name != "print" && ident.Name != "println") {
		return false
	}
	_, ok = s.info.Uses[ident].(*types.Builtin)
	return ok
}

func (s *bindingSearch) resultUseControl(use *ast.Ident, obj types.Object) (*ast.IfStmt, resultControl) {
	for cur := ast.Node(use); cur != nil; cur = s.parents[cur] {
		branch, ok := s.parents[cur].(*ast.IfStmt)
		if !ok {
			continue
		}
		if !nodeContains(branch.Cond, cur) {
			return nil, resultUncertain
		}
		target := resultControlTarget{branch: branch, obj: obj}
		if !resultConditionExact(branch.Cond, s.info, target) {
			return nil, resultUncertain
		}
		return branch, resultExact
	}
	return nil, resultUncertain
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

func controllingResultIf(info *types.Info, parents map[ast.Node]ast.Node, call *ast.CallExpr) (*ast.IfStmt, bool) {
	for cur := ast.Node(call); cur != nil; cur = parents[cur] {
		parent := parents[cur]
		branch, ok := parent.(*ast.IfStmt)
		if !ok {
			continue
		}
		if nodeContains(branch.Cond, cur) {
			target := resultControlTarget{branch: branch, call: call}
			return branch, resultConditionExact(branch.Cond, info, target)
		}
		return nil, false
	}
	return nil, false
}

func resultConditionExact(cond ast.Expr, info *types.Info, target resultControlTarget) bool {
	_, exact, uses := evalResultCondition(cond, info, target, true)
	return exact && uses
}

type triState uint8

const (
	triFalse triState = iota
	triTrue
	triUnknown
)

func boolState(value bool) triState {
	if value {
		return triTrue
	}
	return triFalse
}

func evalResultCondition(expr ast.Expr, info *types.Info, target resultControlTarget, value bool) (state triState, exact, uses bool) {
	expr = ast.Unparen(expr)
	if state, exact, uses, leaf := evalResultLeaf(expr, info, target, value); leaf {
		return state, exact, uses
	}
	if unary, ok := expr.(*ast.UnaryExpr); ok {
		return evalResultUnary(unary, info, target, value)
	}
	if binary, ok := expr.(*ast.BinaryExpr); ok {
		return evalResultBinary(binary, info, target, value)
	}
	if containsResultTarget(expr, info, target) {
		return triUnknown, false, true
	}
	return triUnknown, true, false
}

func evalResultLeaf(expr ast.Expr, info *types.Info, target resultControlTarget, value bool) (state triState, exact, uses, leaf bool) {
	if target.call != nil && expr == ast.Expr(target.call) {
		return boolState(value), true, true, true
	}
	if ident, ok := expr.(*ast.Ident); ok && target.obj != nil && info.Uses[ident] == target.obj {
		return boolState(value), true, true, true
	}
	if constantValue := info.Types[expr].Value; constantValue != nil && constantValue.Kind() == constant.Bool {
		return boolState(constant.BoolVal(constantValue)), true, false, true
	}
	return triUnknown, false, false, false
}

func evalResultUnary(expr *ast.UnaryExpr, info *types.Info, target resultControlTarget, value bool) (state triState, exact, uses bool) {
	if expr.Op != token.NOT {
		if containsResultTarget(expr, info, target) {
			return triUnknown, false, true
		}
		return triUnknown, true, false
	}
	inner, innerExact, innerUses := evalResultCondition(expr.X, info, target, value)
	return triNot(inner), innerExact, innerUses
}

func evalResultBinary(expr *ast.BinaryExpr, info *types.Info, target resultControlTarget, value bool) (state triState, exact, uses bool) {
	left, leftExact, leftUses := evalResultCondition(expr.X, info, target, value)
	right, rightExact, rightUses := evalResultCondition(expr.Y, info, target, value)
	exact = leftExact && rightExact
	uses = leftUses || rightUses
	if expr.Op == token.LAND {
		return triAnd(left, right), exact, uses
	}
	if expr.Op == token.LOR {
		return triOr(left, right), exact, uses
	}
	if expr.Op == token.EQL {
		return triEqual(left, right), exact, uses
	}
	if expr.Op == token.NEQ {
		return triNot(triEqual(left, right)), exact, uses
	}
	return triUnknown, exact, uses
}

func containsResultTarget(expr ast.Expr, info *types.Info, target resultControlTarget) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if found {
			return false
		}
		if target.call != nil && n == ast.Node(target.call) {
			found = true
		}
		if ident, ok := n.(*ast.Ident); ok && target.obj != nil && info.Uses[ident] == target.obj {
			found = true
		}
		return !found
	})
	return found
}

func triNot(value triState) triState {
	if value == triFalse {
		return triTrue
	}
	if value == triTrue {
		return triFalse
	}
	return triUnknown
}

func triAnd(left, right triState) triState {
	if left == triFalse || right == triFalse {
		return triFalse
	}
	if left == triTrue && right == triTrue {
		return triTrue
	}
	return triUnknown
}

func triOr(left, right triState) triState {
	if left == triTrue || right == triTrue {
		return triTrue
	}
	if left == triFalse && right == triFalse {
		return triFalse
	}
	return triUnknown
}

func triEqual(left, right triState) triState {
	if left == triUnknown || right == triUnknown {
		return triUnknown
	}
	return boolState(left == right)
}

func (s *bindingSearch) resultCanReachLaunch(graph *flow.Graph, call *ast.CallExpr, targets []resultControlTarget, site ast.Node, value bool) bool {
	allowEdge := func(node ast.Node, edge int) bool {
		return s.resultEdgeAllowed(node, edge, targets, value)
	}
	return graph.ReachesConstrained(call, site, allowEdge, nil)
}

func (s *bindingSearch) resultEdgeAllowed(node ast.Node, edge int, targets []resultControlTarget, value bool) bool {
	target := resultTargetForCondition(node, targets)
	if target == nil {
		return true
	}
	outcome, exact, uses := evalResultCondition(target.branch.Cond, s.info, *target, value)
	if !exact || !uses || outcome == triUnknown {
		return true
	}
	return outcomeAllowsEdge(outcome, edge)
}

func resultTargetForCondition(node ast.Node, targets []resultControlTarget) *resultControlTarget {
	for index := range targets {
		if node == targets[index].branch.Cond {
			return &targets[index]
		}
	}
	return nil
}

func outcomeAllowsEdge(outcome triState, edge int) bool {
	if outcome == triTrue {
		return edge == 0
	}
	return edge == 1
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

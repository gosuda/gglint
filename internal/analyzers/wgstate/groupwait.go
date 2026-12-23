package wgstate

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/ctrlflow"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/astutil"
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
			checkGroupCall(pass, fn, call)
		}
		return true
	})
}

func checkGroupCall(pass *analysis.Pass, fn ast.Node, call *ast.CallExpr) {
	sp, ok := flow.GroupSpawn(pass.TypesInfo, call)
	if !ok || sp.Group.Root == nil || sp.Body == nil || sp.Body.Body == nil {
		return
	}
	originals := originalGroupKeys(pass, fn, sp.Group, sp.Site)
	waits, writes := groupWaitSites(pass.TypesInfo, pass.Files, sp.Body, sp.Group, originals)
	if len(waits) == 0 {
		return
	}
	graph := flow.NewGraph(pass, sp.Body)
	// A self-wait remains possible if any path reaches Wait with the
	// original receiver. The arguments are evaluated before an assignment.
	transfer := func(n ast.Node, original bool) bool {
		return groupTransfer(writes, n, original)
	}
	flow.Forward(graph, true, transfer, func(a, b bool) bool { return a || b }, func(n ast.Node, original bool) {
		if original {
			reportGroupWaits(pass, graph, n, waits)
		}
	})
}

func groupTransfer(writes map[ast.Node]receiverWrite, n ast.Node, original bool) bool {
	switch writes[n] {
	case writeReplace:
		return false
	case writePreserve, writeUnknown:
		return true
	case writeNone:
		return original
	}
	return original
}

type receiverWrite uint8

const (
	writeNone receiverWrite = iota
	writeUnknown
	writePreserve
	writeReplace
)

func groupWaitSites(info *types.Info, files []*ast.File, lit *ast.FuncLit, k flow.Key, originals []flow.Key) (waitsOut []*ast.CallExpr, writesOut map[ast.Node]receiverWrite) {
	var waits []*ast.CallExpr
	writes := make(map[ast.Node]receiverWrite)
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
				writes[n] = assignmentWrite(info, files, n, k, originals)
			}
		case *ast.RangeStmt:
			if flow.Assigns(info, n, k) {
				// The CFG represents a range header by its expression. Its
				// assignment happens only on the iteration edge, so retain the
				// original receiver as a possibility.
				writes[n.X] = writeUnknown
			}
		}
		return true
	})
	return waits, writes
}

func originalGroupKeys(pass *analysis.Pass, fn ast.Node, key flow.Key, site ast.Node) []flow.Key {
	original := originalGroupKey(pass, fn, key, site)
	originals := []flow.Key{original}
	for _, rhs := range repeatedLaunchWrites(pass, fn, key, site) {
		if pointee, ok := boundObject(pass.TypesInfo, pass.Files, rhs); ok && !hasGroupKey(originals, pointee) {
			originals = append(originals, pointee)
		}
	}
	return originals
}

func originalGroupKey(pass *analysis.Pass, fn ast.Node, key flow.Key, site ast.Node) flow.Key {
	rhs, uncertain := reachingBinding(pass, fn, key.Root, site)
	if rhs == nil && uncertain {
		return key
	}
	if rhs == nil {
		rhs = definingValue(pass.TypesInfo, pass.Files, key.Root)
	}
	if rhs == nil {
		return key
	}
	if key.Path != "" {
		rhs = compositePathValue(pass.TypesInfo, rhs, strings.Split(strings.TrimPrefix(key.Path, "."), "."))
		if rhs == nil {
			return key
		}
	}
	if pointee, ok := boundObject(pass.TypesInfo, pass.Files, rhs); ok {
		return pointee
	}
	return key
}

func repeatedLaunchWrites(pass *analysis.Pass, fn ast.Node, key flow.Key, site ast.Node) []ast.Expr {
	if key.Path != "" {
		return nil
	}
	info := pass.TypesInfo
	outer, inner := flow.RepeatedLoops(info, flow.Loops(fn), site, key.Root)
	loop := outer
	if loop.Body == nil {
		loop = inner
	}
	if loop.Body == nil {
		return nil
	}
	var out []ast.Expr
	ast.Inspect(loop.Body, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok {
			return lit == fn
		}
		assign, ok := n.(*ast.AssignStmt)
		if !ok || !expressionsContain(assign.Rhs, site) {
			return true
		}
		if rhs := boundKeyRHS(info, assign.Lhs, assign.Rhs, key); rhs != nil {
			out = append(out, rhs)
		}
		return true
	})
	if overwritesBeforeLaunch(pass, fn, loop, key, site, out) {
		return nil
	}
	return out
}

// overwritesBeforeLaunch reports whether every trip back to site crosses a
// receiver write outside the launching assignment itself.
func overwritesBeforeLaunch(pass *analysis.Pass, fn ast.Node, loop flow.Loop, key flow.Key, site ast.Node, candidates []ast.Expr) bool {
	graph := flow.NewGraph(pass, fn)
	var writes []ast.Node
	ast.Inspect(loop.Body, func(n ast.Node) bool {
		if _, nested := n.(*ast.FuncLit); nested {
			return false
		}
		assign, ok := n.(*ast.AssignStmt)
		if ok && !expressionsContain(assign.Rhs, site) && assignmentWritesExactKey(pass.TypesInfo, assign, key) && !assignmentCanPreserveKeys(pass.TypesInfo, assign, key, candidates) {
			writes = append(writes, assign)
		}
		return true
	})
	if len(writes) == 0 {
		return false
	}
	avoid := func(n ast.Node) bool {
		for _, write := range writes {
			if graph.SameNode(n, write) {
				return true
			}
		}
		return false
	}
	return !graph.Reaches(site, site, avoid)
}

func assignmentCanPreserveKeys(info *types.Info, assign *ast.AssignStmt, key flow.Key, candidates []ast.Expr) bool {
	if len(assign.Lhs) != len(assign.Rhs) {
		return true
	}
	for index, lhs := range assign.Lhs {
		written, ok := assignmentKeyOf(info, lhs)
		if !ok || written != key || index >= len(assign.Rhs) {
			continue
		}
		if assignmentRHSMayPreserveKey(info, assign.Rhs[index], key, candidates) {
			return true
		}
	}
	return false
}

func assignmentRHSMayPreserveKey(info *types.Info, rhs ast.Expr, key flow.Key, candidates []ast.Expr) bool {
	if directlyFreshAllocation(info, rhs) {
		return false
	}
	rhsKey, ok := receiverExprKey(info, rhs)
	if !ok {
		return true
	}
	if rhsKey == key {
		return true
	}
	for _, candidate := range candidates {
		candidateKey, ok := receiverExprKey(info, candidate)
		if ok && rhsKey == candidateKey {
			return true
		}
	}
	return false
}

func receiverExprKey(info *types.Info, expr ast.Expr) (flow.Key, bool) {
	switch x := ast.Unparen(expr).(type) {
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			return flow.KeyOf(info, x.X)
		}
	case *ast.Ident:
		return flow.KeyOf(info, x)
	}
	return flow.Key{}, false
}

func assignmentWritesExactKey(info *types.Info, assign *ast.AssignStmt, key flow.Key) bool {
	for _, target := range assign.Lhs {
		written, ok := assignmentKeyOf(info, target)
		if ok && written == key {
			return true
		}
	}
	return false
}

func hasGroupKey(keys []flow.Key, key flow.Key) bool {
	return slices.Contains(keys, key)
}

type bindingValue struct {
	stmt ast.Stmt
	rhs  ast.Expr
	pos  token.Pos
}

// reachingBinding finds the latest binding whose execution dominates the
// launch. A write that can intervene without dominating the launch makes the
// receiver unknown rather than letting an old initializer stand in for it.
func reachingBinding(pass *analysis.Pass, fn ast.Node, root types.Object, site ast.Node) (ast.Expr, bool) {
	return searchBinding(pass, pass.TypesInfo, pass.Files, flow.NewGraph(pass, fn), root, site)
}

func searchBinding(pass *analysis.Pass, info *types.Info, files []*ast.File, graph *flow.Graph, root types.Object, site ast.Node) (ast.Expr, bool) {
	return searchBindingKey(pass, info, files, graph, flow.Key{Root: root}, site)
}

func searchBindingKey(pass *analysis.Pass, info *types.Info, files []*ast.File, graph *flow.Graph, key flow.Key, site ast.Node) (ast.Expr, bool) {
	file := fileAt(files, site.Pos())
	if file == nil {
		return nil, true
	}
	search := bindingSearch{
		pass:    pass,
		info:    info,
		key:     key,
		parents: parentMap(file),
		graph:   graph,
		site:    site,
	}
	search.outerGraph, search.outerSite = outerInvocationGraph(pass, search.parents, graph)
	ast.Inspect(file, search.visit)
	return search.result()
}

type bindingSearch struct {
	pass         *analysis.Pass
	info         *types.Info
	key          flow.Key
	parents      map[ast.Node]ast.Node
	graph        *flow.Graph
	outerGraph   *flow.Graph
	site         ast.Node
	outerSite    ast.Node
	best         *bindingValue
	uncertain    bool
	uncertainPos token.Pos
	interfering  []ast.Node
}

func (s *bindingSearch) visit(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.AssignStmt:
		s.collect(n, n.Lhs, n.Rhs)
	case *ast.DeclStmt:
		s.collectDecl(n)
	}
	return true
}

func (s *bindingSearch) collectDecl(stmt *ast.DeclStmt) {
	gd, ok := stmt.Decl.(*ast.GenDecl)
	if !ok {
		return
	}
	for _, spec := range gd.Specs {
		if vs, ok := spec.(*ast.ValueSpec); ok {
			s.collect(stmt, identExprs(vs.Names), vs.Values)
		}
	}
}

func directlyFreshAllocation(info *types.Info, rhs ast.Expr) bool {
	switch x := ast.Unparen(rhs).(type) {
	case *ast.CallExpr:
		return isNewCall(info, x)
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			_, ok := ast.Unparen(x.X).(*ast.CompositeLit)
			return ok
		}
	}
	return false
}

func (s *bindingSearch) collect(stmt ast.Stmt, lhs, rhs []ast.Expr) {
	if expressionsContain(rhs, s.site) {
		return
	}
	value := boundKeyRHS(s.info, lhs, rhs, s.key)
	if value == nil {
		s.recordUnboundOverlap(stmt, lhs)
		return
	}
	if !s.reachesLaunch(stmt) {
		if s.outsideGraph(stmt) && s.outerGraph == nil {
			s.recordUnknown(stmt.Pos())
		}
		return
	}
	b := bindingValue{stmt: stmt, rhs: value, pos: stmt.Pos()}
	if s.dominatesLaunch(stmt) {
		s.recordDominating(b)
		return
	}
	if s.best == nil || b.pos > s.best.pos {
		s.interfering = append(s.interfering, stmt)
		s.recordUnknown(b.pos)
	}
}

func (s *bindingSearch) outsideGraph(stmt ast.Stmt) bool {
	root := s.graph.Root()
	if root == nil {
		return false
	}
	for cur := ast.Node(stmt); cur != nil; cur = s.parents[cur] {
		if cur == root {
			return false
		}
	}
	return true
}

func (s *bindingSearch) recordUnboundOverlap(stmt ast.Stmt, lhs []ast.Expr) {
	if !assignmentOverlapsKey(s.info, lhs, s.key) {
		return
	}
	if s.outsideGraph(stmt) {
		if s.outerGraph == nil || s.reachesLaunch(stmt) {
			s.recordUnknown(stmt.Pos())
		}
		return
	}
	if s.reachesLaunch(stmt) {
		s.recordUnknown(stmt.Pos())
	}
}

func (s *bindingSearch) reachesLaunch(stmt ast.Stmt) bool {
	if s.outsideGraph(stmt) {
		if s.outerGraph == nil {
			return false
		}
		if s.outerGraph.Reaches(stmt, s.outerSite, nil) {
			return true
		}
		invocation := directInvocationProxy(s.parents, stmt)
		return invocation != nil && s.outerGraph.Reaches(invocation, s.outerSite, nil)
	}
	if s.graph == nil || s.graph.Reaches(stmt, s.site, nil) {
		return true
	}
	invocation := directInvocationProxy(s.parents, stmt)
	return invocation != nil && s.graph.Reaches(invocation, s.site, nil)
}

func outerInvocationGraph(pass *analysis.Pass, parents map[ast.Node]ast.Node, graph *flow.Graph) (*flow.Graph, ast.Node) {
	if pass == nil || graph == nil {
		return nil, nil
	}
	lit, ok := graph.Root().(*ast.FuncLit)
	if !ok || lit.Body == nil {
		return nil, nil
	}
	invocation := directInvocationProxy(parents, lit.Body)
	if invocation == nil {
		return nil, nil
	}
	owner := enclosingFunction(parents, invocation)
	if owner == nil || owner == lit {
		return nil, nil
	}
	outer := flow.NewGraph(pass, owner)
	if outer == nil {
		return nil, nil
	}
	return outer, invocation
}

func enclosingFunction(parents map[ast.Node]ast.Node, node ast.Node) ast.Node {
	for cur := parents[node]; cur != nil; cur = parents[cur] {
		switch cur.(type) {
		case *ast.FuncDecl, *ast.FuncLit:
			return cur
		}
	}
	return nil
}

func directInvocationProxy(parents map[ast.Node]ast.Node, node ast.Node) ast.Node {
	current := node
	for {
		call, nested := synchronousInvocation(parents, current)
		if call == nil {
			return nil
		}
		if !nested {
			return call
		}
		current = call
	}
}

func synchronousInvocation(parents map[ast.Node]ast.Node, node ast.Node) (*ast.CallExpr, bool) {
	lit := enclosingFuncLiteral(parents, node)
	if lit == nil {
		return nil, false
	}
	fun := invocationFun(parents, lit)
	call, ok := parents[fun].(*ast.CallExpr)
	if !ok || ast.Unparen(call.Fun) != fun {
		return nil, false
	}
	switch parents[call].(type) {
	case *ast.DeferStmt, *ast.GoStmt:
		return nil, false
	}
	return call, enclosingFuncLiteral(parents, call) != nil
}

func invocationFun(parents map[ast.Node]ast.Node, lit *ast.FuncLit) ast.Node {
	fun := ast.Node(lit)
	for {
		parent := parents[fun]
		if _, ok := parent.(*ast.ParenExpr); !ok {
			return fun
		}
		fun = parent
	}
}

func enclosingFuncLiteral(parents map[ast.Node]ast.Node, node ast.Node) *ast.FuncLit {
	for cur := parents[node]; cur != nil; cur = parents[cur] {
		if lit, ok := cur.(*ast.FuncLit); ok {
			return lit
		}
	}
	return nil
}

func (s *bindingSearch) recordUnknown(pos token.Pos) {
	s.uncertain = true
	if pos > s.uncertainPos {
		s.uncertainPos = pos
	}
}

func (s *bindingSearch) dominatesLaunch(stmt ast.Stmt) bool {
	if s.outsideGraph(stmt) {
		if s.outerGraph == nil {
			return false
		}
		if s.outerGraph.Dominates(stmt, s.outerSite) {
			return true
		}
		invocation, nested := synchronousInvocation(s.parents, stmt)
		return invocation != nil && !nested && s.outerGraph.Dominates(invocation, s.outerSite) && unconditionalLiteralStatement(s.parents, stmt)
	}
	if s.graph != nil {
		return s.graph.Dominates(stmt, s.site)
	}
	return statementDominates(s.parents, stmt, s.site)
}

func (s *bindingSearch) recordDominating(b bindingValue) {
	if s.best != nil && b.pos <= s.best.pos {
		return
	}
	latest := b
	s.best = &latest
	if b.pos > s.uncertainPos {
		s.uncertain = false
	}
}

func (s *bindingSearch) result() (ast.Expr, bool) {
	if s.best == nil {
		return nil, s.uncertain
	}
	if s.uncertain && !s.bestCanBypassInterference() {
		return nil, true
	}
	return s.best.rhs, s.uncertain
}

func (s *bindingSearch) bestCanBypassInterference() bool {
	if s.graph == nil || len(s.interfering) == 0 {
		return false
	}
	if slices.ContainsFunc(s.interfering, func(write ast.Node) bool { return conditionallyInvokedWrite(s.parents, write) }) {
		return true
	}
	return s.graph.Reaches(s.best.stmt, s.site, func(n ast.Node) bool {
		return slices.ContainsFunc(s.interfering, func(write ast.Node) bool { return s.graph.SameNode(n, write) })
	})
}

func expressionsContain(exprs []ast.Expr, node ast.Node) bool {
	for _, expr := range exprs {
		if expr.Pos() <= node.Pos() && node.End() <= expr.End() {
			return true
		}
	}
	return false
}

func fileAt(files []*ast.File, pos token.Pos) *ast.File {
	for _, file := range files {
		if file.Pos() <= pos && pos < file.End() {
			return file
		}
	}
	return nil
}

func boundKeyRHS(info *types.Info, lhs, rhs []ast.Expr, key flow.Key) ast.Expr {
	if len(lhs) != len(rhs) {
		return nil
	}
	for i, target := range lhs {
		written, ok := assignmentKeyOf(info, target)
		if !ok {
			continue
		}
		if value, ok := projectedReceiverValue(info, rhs[i], written, key); ok {
			return value
		}
	}
	return nil
}

func assignmentKeyOf(info *types.Info, target ast.Expr) (flow.Key, bool) {
	if id, ok := ast.Unparen(target).(*ast.Ident); ok {
		if v, ok := info.Defs[id].(*types.Var); ok {
			return flow.Key{Root: v}, true
		}
	}
	return flow.KeyOf(info, target)
}

func projectedReceiverValue(info *types.Info, rhs ast.Expr, written, receiver flow.Key) (ast.Expr, bool) {
	path, ok := receiverProjection(written, receiver)
	if !ok {
		return nil, false
	}
	if len(path) == 0 {
		return rhs, true
	}
	value := compositePathValue(info, rhs, path)
	return value, value != nil
}

func assignmentOverlapsKey(info *types.Info, lhs []ast.Expr, key flow.Key) bool {
	for _, target := range lhs {
		written, ok := assignmentKeyOf(info, target)
		if ok && overlappingKey(written, key) {
			return true
		}
	}
	return false
}

func parentMap(file *ast.File) map[ast.Node]ast.Node {
	parents := make(map[ast.Node]ast.Node)
	astutil.Apply(file, func(c *astutil.Cursor) bool {
		if parent := c.Parent(); parent != nil {
			parents[c.Node()] = parent
		}
		return true
	}, nil)
	return parents
}

func statementDominates(parents map[ast.Node]ast.Node, stmt, site ast.Node) bool {
	for cur := site; cur != nil; {
		if _, nested := cur.(*ast.FuncLit); nested {
			return false
		}
		dominates, decided := dominationAtBlock(parents, stmt, cur)
		if decided {
			return dominates
		}
		cur = parents[cur]
	}
	return false
}

func dominationAtBlock(parents map[ast.Node]ast.Node, stmt, cur ast.Node) (dominates, decided bool) {
	parent := parents[cur]
	list, ok := stmtList(parent)
	if !ok {
		return false, false
	}
	before, after := statementIndices(parents, list, stmt, cur)
	if before < 0 || after < 0 {
		return false, false
	}
	return before < after, true
}

func statementIndices(parents map[ast.Node]ast.Node, list []ast.Stmt, stmt, cur ast.Node) (before, after int) {
	before, after = -1, -1
	for i, child := range list {
		if transparentlyContains(parents, child, stmt) {
			before = i
		}
		if child == cur {
			after = i
		}
	}
	return before, after
}

func transparentlyContains(parents map[ast.Node]ast.Node, ancestor, node ast.Node) bool {
	for cur := node; cur != nil; cur = parents[cur] {
		switch cur.(type) {
		case *ast.FuncLit, *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt, *ast.CaseClause, *ast.CommClause:
			return false
		}
		if cur == ancestor {
			return true
		}
	}
	return false
}

func definingValue(info *types.Info, files []*ast.File, root types.Object) ast.Expr {
	var out ast.Expr
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			if out != nil {
				return false
			}
			switch n := n.(type) {
			case *ast.AssignStmt:
				out = definedRHS(info, n.Lhs, n.Rhs, root)
			case *ast.ValueSpec:
				out = definedRHS(info, identExprs(n.Names), n.Values, root)
			}
			return out == nil
		})
		if out != nil {
			break
		}
	}
	return out
}

func definedRHS(info *types.Info, lhs, rhs []ast.Expr, root types.Object) ast.Expr {
	if len(lhs) != len(rhs) {
		return nil
	}
	for i, target := range lhs {
		id, ok := ast.Unparen(target).(*ast.Ident)
		if ok && info.Defs[id] == root {
			return rhs[i]
		}
	}
	return nil
}

func identExprs(ids []*ast.Ident) []ast.Expr {
	out := make([]ast.Expr, 0, len(ids))
	for _, id := range ids {
		out = append(out, id)
	}
	return out
}

func boundObject(info *types.Info, files []*ast.File, rhs ast.Expr) (flow.Key, bool) {
	switch x := ast.Unparen(rhs).(type) {
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			return flow.KeyOf(info, x.X)
		}
	case *ast.Ident:
		return stableIdentKey(info, files, x)
	}
	return flow.Key{}, false
}

func stableIdentKey(info *types.Info, files []*ast.File, id *ast.Ident) (flow.Key, bool) {
	identity, ok := resolveIdentIdentity(info, files, id, 0)
	if !ok {
		return flow.Key{}, false
	}
	return identity.key, true
}

type identityClass uint8

const (
	identityOpaque identityClass = iota
	identityFresh
	identityAddress
	identityParameter
	identityDistinct
)

type groupIdentity struct {
	key   flow.Key
	class identityClass
	alloc ast.Expr
}

func resolveIdentIdentity(info *types.Info, files []*ast.File, id *ast.Ident, depth int) (groupIdentity, bool) {
	if depth >= 8 {
		return groupIdentity{}, false
	}
	obj, ok := info.Uses[id].(*types.Var)
	if !ok || objectReassigned(info, files, obj) {
		return groupIdentity{}, false
	}
	key, ok := flow.KeyOf(info, id)
	if !ok {
		return groupIdentity{}, false
	}
	bound := definingValue(info, files, obj)
	if bound == nil {
		return groupIdentity{key: key, class: identityOpaque}, true
	}
	return resolveBoundIdentity(info, files, key, bound, depth)
}

func resolveBoundIdentity(info *types.Info, files []*ast.File, key flow.Key, bound ast.Expr, depth int) (groupIdentity, bool) {
	switch x := ast.Unparen(bound).(type) {
	case *ast.Ident:
		return resolveIdentIdentity(info, files, x, depth+1)
	case *ast.UnaryExpr:
		if x.Op != token.AND {
			return groupIdentity{}, false
		}
		pointee, ok := flow.KeyOf(info, x.X)
		if !ok {
			return groupIdentity{}, false
		}
		return groupIdentity{key: pointee, class: identityAddress}, true
	case *ast.CallExpr:
		if isNewCall(info, x) {
			return groupIdentity{key: key, class: identityFresh, alloc: x}, true
		}
	}
	return groupIdentity{}, false
}

func assignmentWrite(info *types.Info, files []*ast.File, assign *ast.AssignStmt, key flow.Key, originals []flow.Key) receiverWrite {
	out := writeNone
	for i, lhs := range assign.Lhs {
		if !targetMatches(info, lhs, key) {
			continue
		}
		if len(assign.Lhs) != len(assign.Rhs) {
			return writeUnknown
		}
		out = maxWrite(out, rhsWrite(info, files, assign.Rhs[i], originals))
	}
	if out == writeNone {
		return writeUnknown
	}
	return out
}

func targetMatches(info *types.Info, lhs ast.Expr, key flow.Key) bool {
	k, ok := flow.KeyOf(info, lhs)
	return ok && k.Root == key.Root && (k.Path == key.Path || len(key.Path) > len(k.Path) && key.Path[:len(k.Path)+1] == k.Path+".")
}

func rhsWrite(info *types.Info, files []*ast.File, rhs ast.Expr, originals []flow.Key) receiverWrite {
	switch x := ast.Unparen(rhs).(type) {
	case *ast.UnaryExpr:
		if x.Op != token.AND {
			return writeUnknown
		}
		if _, ok := ast.Unparen(x.X).(*ast.CompositeLit); ok {
			return writeReplace
		}
		k, ok := flow.KeyOf(info, x.X)
		if !ok {
			return writeUnknown
		}
		if hasGroupKey(originals, k) {
			return writePreserve
		}
		return writeReplace
	case *ast.CallExpr:
		if isNewCall(info, x) {
			return writeReplace
		}
	case *ast.Ident:
		return identWrite(info, files, x, originals)
	}
	return writeUnknown
}

func identWrite(info *types.Info, files []*ast.File, id *ast.Ident, originals []flow.Key) receiverWrite {
	identity, ok := resolveIdentIdentity(info, files, id, 0)
	if !ok {
		return writeUnknown
	}
	if hasGroupKey(originals, identity.key) {
		return writePreserve
	}
	if identity.class != identityOpaque {
		return writeReplace
	}
	return writeUnknown
}

func objectReassigned(info *types.Info, files []*ast.File, obj types.Object) bool {
	for _, file := range files {
		if objectReassignedInFile(info, file, obj) {
			return true
		}
	}
	return false
}

func objectReassignedInFile(info *types.Info, file *ast.File, obj types.Object) bool {
	reassigned := false
	ast.Inspect(file, func(n ast.Node) bool {
		if reassigned {
			return false
		}
		if assignmentReassigns(info, n, obj) {
			reassigned = true
			return false
		}
		return true
	})
	return reassigned
}

func assignmentReassigns(info *types.Info, n ast.Node, obj types.Object) bool {
	switch n := n.(type) {
	case *ast.AssignStmt:
		return targetsUse(info, n.Lhs, obj)
	case *ast.RangeStmt:
		return targetsReassign(info, rangeTargets(n), obj)
	}
	return false
}

func rangeTargets(n *ast.RangeStmt) []ast.Expr {
	var out []ast.Expr
	if n.Key != nil {
		out = append(out, n.Key)
	}
	if n.Value != nil {
		out = append(out, n.Value)
	}
	return out
}

func targetsUse(info *types.Info, targets []ast.Expr, obj types.Object) bool {
	for _, target := range targets {
		id, ok := ast.Unparen(target).(*ast.Ident)
		if ok && info.Uses[id] == obj {
			return true
		}
	}
	return false
}

func targetsReassign(info *types.Info, targets []ast.Expr, obj types.Object) bool {
	for _, target := range targets {
		id, ok := ast.Unparen(target).(*ast.Ident)
		if ok && (info.Uses[id] == obj || info.Defs[id] == obj) {
			return true
		}
	}
	return false
}

func isNewCall(info *types.Info, call *ast.CallExpr) bool {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok || len(call.Args) != 1 {
		return false
	}
	b, ok := info.Uses[id].(*types.Builtin)
	return ok && b.Name() == "new"
}

func maxWrite(a, b receiverWrite) receiverWrite {
	if a == writeReplace || b == writeReplace {
		return writeReplace
	}
	if a == writeUnknown || b == writeUnknown {
		return writeUnknown
	}
	if a == writePreserve || b == writePreserve {
		return writePreserve
	}
	return writeNone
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

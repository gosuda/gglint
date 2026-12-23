package wgstate

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/ctrlflow"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/types/typeutil"

	"github.com/gosuda/gglint/internal/flow"
)

var doneskipAnalyzer = &analysis.Analyzer{
	Name:     "doneskip",
	Doc:      "report a return in a function literal started by go, errgroup Go or TryGo, or WaitGroup Go that skips a direct or deferred WaitGroup Done call; a return inside a loop that also calls Done on a path that continues the loop is not reported; a call that passes the group silences it, as does panic or testing FailNow, Fatal, or Skip, though testing calls still hang in a spawned goroutine; named functions are not checked",
	Requires: []*analysis.Analyzer{inspect.Analyzer, ctrlflow.Analyzer},
	Run:      runDoneskip,
}

func runDoneskip(pass *analysis.Pass) (any, error) {
	eachFunc(pass, func(fn ast.Node) {
		for _, s := range flow.Spawns(pass, fn) {
			if s.Body == nil || s.Body.Body == nil {
				continue
			}
			checkDoneskip(pass, fn, s.Site, s.Body)
		}
	})
	return nil, nil
}

type doneCall struct {
	key  flow.Key
	text string
	pos  token.Pos
	node ast.Node
}

func checkDoneskip(pass *analysis.Pass, fn, site ast.Node, lit *ast.FuncLit) {
	dones := collectDones(pass.TypesInfo, lit)
	if len(dones) == 0 {
		return
	}
	g := flow.NewGraph(pass, lit)
	reported := make(reportedReleases)
	for _, d := range dones {
		setup := doneSetup(pass, fn, site, lit, g, d)
		release := releaseContext{pass: pass, info: pass.TypesInfo, graph: g, fn: fn, lit: lit, done: d, setup: setup, reported: reported}
		checkRelease(release)
	}
}

type setupEvidence struct {
	callerAdd         bool
	addCalls          []*ast.CallExpr
	parameterPossible bool
}

func doneSetup(pass *analysis.Pass, fn, site ast.Node, lit *ast.FuncLit, graph *flow.Graph, d doneCall) setupEvidence {
	setupKey := d.key
	if callbackParameter(pass.TypesInfo, lit, d.key.Root) {
		actual, ok := spawnedArgumentKey(pass.TypesInfo, site, lit, d.key)
		if !ok {
			return setupEvidence{}
		}
		if callbackReplacesKey(pass.TypesInfo, pass.Files, lit, graph, d, actual) {
			return setupEvidence{}
		}
		setupKey = actual
	}
	addCalls, callerAdd := spawnSetupReaches(pass, fn, site, setupKey)
	return setupEvidence{
		callerAdd:         callerAdd,
		addCalls:          addCalls,
		parameterPossible: enclosingParameter(pass.TypesInfo, fn, setupKey.Root),
	}
}

func spawnedArgumentKey(info *types.Info, site ast.Node, lit *ast.FuncLit, key flow.Key) (flow.Key, bool) {
	goStmt, ok := site.(*ast.GoStmt)
	if !ok || ast.Unparen(goStmt.Call.Fun) != lit {
		return flow.Key{}, false
	}
	index, parameterType := spawnedParameter(info, lit, key.Root)
	if index < 0 || index >= len(goStmt.Call.Args) || parameterType == nil {
		return flow.Key{}, false
	}
	if !copiedReceiverReference(parameterType, key.Path) {
		return flow.Key{}, false
	}
	argKey, ok := flow.KeyOf(info, goStmt.Call.Args[index])
	if !ok {
		return flow.Key{}, false
	}
	return flow.Key{Root: argKey.Root, Path: argKey.Path + key.Path}, true
}

func copiedReceiverReference(parameterType types.Type, path string) bool {
	current := types.Unalias(parameterType)
	if isPointerType(current) {
		return true
	}
	if path == "" {
		return false
	}
	for name := range strings.SplitSeq(strings.TrimPrefix(path, "."), ".") {
		var ok bool
		current, ok = receiverFieldType(current, name)
		if !ok {
			return false
		}
		if isPointerType(current) {
			return true
		}
	}
	return false
}

func isPointerType(typ types.Type) bool {
	_, pointer := types.Unalias(typ).Underlying().(*types.Pointer)
	return pointer
}

func receiverFieldType(current types.Type, name string) (types.Type, bool) {
	current = types.Unalias(current)
	for {
		pointer, ok := current.Underlying().(*types.Pointer)
		if !ok {
			break
		}
		current = types.Unalias(pointer.Elem())
	}
	st, ok := current.Underlying().(*types.Struct)
	if !ok {
		return nil, false
	}
	for field := range st.Fields() {
		if field.Name() == name {
			return field.Type(), true
		}
	}
	return nil, false
}

func callbackReplacesKey(info *types.Info, files []*ast.File, lit *ast.FuncLit, graph *flow.Graph, done doneCall, actual flow.Key) bool {
	replaced := false
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		if replaced {
			return false
		}
		if _, nested := n.(*ast.FuncLit); nested {
			return false
		}
		assign, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		if assignmentProvenReplacement(info, files, assign, done.key, actual) && graph.Dominates(assign, done.node) {
			replaced = true
			return false
		}
		return true
	})
	return replaced
}

func assignmentProvenReplacement(info *types.Info, files []*ast.File, assign *ast.AssignStmt, parameter, actual flow.Key) bool {
	if len(assign.Lhs) != len(assign.Rhs) {
		return false
	}
	proven := false
	for i, lhs := range assign.Lhs {
		written, ok := flow.KeyOf(info, lhs)
		if !ok || !overlappingKey(written, parameter) {
			continue
		}
		rhs, ok := projectedAssignmentRHS(info, assign, i, written, parameter)
		if !ok || !rhsProvenReplacement(info, files, rhs, parameter, actual) {
			return false
		}
		proven = true
	}
	return proven
}

func rhsProvenReplacement(info *types.Info, files []*ast.File, rhs ast.Expr, parameter, actual flow.Key) bool {
	if key, ok := flow.KeyOf(info, rhs); ok && (key == parameter || key == actual) {
		return false
	}
	if directlyFreshAllocation(info, rhs) {
		return true
	}
	switch x := ast.Unparen(rhs).(type) {
	case *ast.UnaryExpr:
		return addressProvenReplacement(info, x, actual)
	case *ast.Ident:
		return identProvenReplacement(info, files, x, actual)
	}
	return false
}

func addressProvenReplacement(info *types.Info, x *ast.UnaryExpr, actual flow.Key) bool {
	if x.Op != token.AND {
		return false
	}
	if key, ok := flow.KeyOf(info, x.X); ok && key == actual {
		return false
	}
	_, ident := ast.Unparen(x.X).(*ast.Ident)
	return ident
}

func identProvenReplacement(info *types.Info, files []*ast.File, id *ast.Ident, actual flow.Key) bool {
	identity, ok := resolveIdentIdentity(info, files, id, 0)
	return ok && identity.key != actual && identity.class != identityOpaque
}

func overlappingKey(a, b flow.Key) bool {
	if a.Root != b.Root {
		return false
	}
	return a.Path == b.Path || strings.HasPrefix(a.Path, b.Path+".") || strings.HasPrefix(b.Path, a.Path+".")
}

func spawnedParameter(info *types.Info, lit *ast.FuncLit, root types.Object) (int, types.Type) {
	index := -1
	position := 0
	var parameterType types.Type
	for _, field := range lit.Type.Params.List {
		for _, name := range field.Names {
			if obj := info.Defs[name]; obj == root {
				index = position
				parameterType = obj.Type()
			}
			position++
		}
	}
	return index, parameterType
}

func enclosingParameter(info *types.Info, fn ast.Node, root types.Object) bool {
	var params *ast.FieldList
	switch fn := fn.(type) {
	case *ast.FuncDecl:
		params = fn.Type.Params
	case *ast.FuncLit:
		params = fn.Type.Params
	}
	if params == nil {
		return false
	}
	for _, field := range params.List {
		for _, name := range field.Names {
			if info.Defs[name] == root {
				return true
			}
		}
	}
	return false
}

func callbackParameter(info *types.Info, lit *ast.FuncLit, root types.Object) bool {
	if lit.Type == nil || lit.Type.Params == nil {
		return false
	}
	for _, field := range lit.Type.Params.List {
		for _, name := range field.Names {
			if info.Defs[name] == root {
				return true
			}
		}
	}
	return false
}

func callbackSetupReaches(info *types.Info, g *flow.Graph, lit *ast.FuncLit, key flow.Key, ret *ast.ReturnStmt) bool {
	reaches := false
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		if reaches {
			return false
		}
		if _, nested := n.(*ast.FuncLit); nested {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		k, _, same := wgKey(info, call, "Add")
		if same && k == key && possiblyPositiveAddArgument(info, call) && g.Reaches(call, ret, nil) {
			reaches = true
			return false
		}
		return true
	})
	return reaches
}

func spawnSetupReaches(pass *analysis.Pass, fn, site ast.Node, key flow.Key) ([]*ast.CallExpr, bool) {
	graph := flow.NewGraph(pass, fn)
	if graph == nil {
		return nil, false
	}
	search := setupSearch{info: pass.TypesInfo, graph: graph, site: site, key: key, root: fn}
	ast.Inspect(fn, search.visit)
	calls := slices.DeleteFunc(slices.Clone(search.calls), func(add *ast.CallExpr) bool {
		return receiverReplacedBeforeSpawn(replacementCheck{info: pass.TypesInfo, files: pass.Files, graph: graph, site: site, key: key, add: add}, fn)
	})
	return calls, len(calls) != 0
}

type setupSearch struct {
	info  *types.Info
	graph *flow.Graph
	site  ast.Node
	key   flow.Key
	root  ast.Node
	calls []*ast.CallExpr
}

func (s *setupSearch) visit(n ast.Node) bool {
	if n != s.root {
		if _, nested := n.(*ast.FuncLit); nested {
			return false
		}
	}
	if call, ok := n.(*ast.CallExpr); ok && s.reachesSpawn(call) {
		s.calls = append(s.calls, call)
	}
	return true
}

func (s *setupSearch) reachesSpawn(call *ast.CallExpr) bool {
	k, _, same := wgKey(s.info, call, "Add")
	if !same || k != s.key || !possiblyPositiveAddArgument(s.info, call) {
		return false
	}
	return s.graph.Reaches(call, s.site, nil)
}

func possiblyPositiveAddArgument(info *types.Info, call *ast.CallExpr) bool {
	delta, ok := addDelta(info, call)
	if !ok {
		return false
	}
	value := info.Types[delta].Value
	return value == nil || constant.Sign(value) > 0
}

func addDelta(info *types.Info, call *ast.CallExpr) (ast.Expr, bool) {
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok {
		return nil, false
	}
	if selection := info.Selections[sel]; selection != nil && selection.Kind() == types.MethodExpr {
		if len(call.Args) != 2 {
			return nil, false
		}
		return call.Args[1], true
	}
	if len(call.Args) != 1 {
		return nil, false
	}
	return call.Args[0], true
}

func collectDones(info *types.Info, lit *ast.FuncLit) []doneCall {
	var dones []doneCall
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		call := releaseCall(n)
		if call == nil {
			return true
		}
		if k, text, ok := wgKey(info, call, "Done"); ok {
			dones = append(dones, doneCall{key: k, text: text, pos: n.Pos(), node: n})
		}
		return true
	})
	return dones
}

func releaseCall(n ast.Node) *ast.CallExpr {
	switch n := n.(type) {
	case *ast.DeferStmt:
		return n.Call
	case *ast.ExprStmt:
		if call, ok := ast.Unparen(n.X).(*ast.CallExpr); ok {
			return call
		}
	}
	return nil
}

func checkRelease(release releaseContext) {
	info := release.info
	d := release.done
	lit := release.lit
	transfer := func(n ast.Node, covered bool) bool {
		return covered || coversReturn(info, n, d.key)
	}
	// A release or registered defer must cover every incoming path.
	flow.Forward(release.graph, false, transfer, func(a, b bool) bool { return a && b }, func(n ast.Node, covered bool) {
		ret, ok := n.(*ast.ReturnStmt)
		if !ok || !release.reportable(ret, covered) {
			return
		}
		if loop := enclosingLoop(lit, ret); loop != nil && loopHasContinuingDone(info, loop, d.key) {
			return
		}
		if release.reported.mark(ret.Pos(), d.key) {
			release.pass.Reportf(ret.Pos(), "this return skips %s.Done(), so any Wait on it blocks forever: defer the Done call", d.text)
		}
	})
}

type reportedReleases map[token.Pos]map[flow.Key]bool

func (r reportedReleases) mark(pos token.Pos, key flow.Key) bool {
	keys := r[pos]
	if keys == nil {
		keys = make(map[flow.Key]bool)
		r[pos] = keys
	}
	if keys[key] {
		return false
	}
	keys[key] = true
	return true
}

type releaseContext struct {
	pass     *analysis.Pass
	info     *types.Info
	graph    *flow.Graph
	fn       ast.Node
	lit      *ast.FuncLit
	done     doneCall
	setup    setupEvidence
	reported reportedReleases
}

func (r releaseContext) reportable(ret *ast.ReturnStmt, covered bool) bool {
	if covered || r.done.pos < ret.End() || laterCallbackLocal(r.info, r.lit, r.done.key, ret) {
		return false
	}
	if r.setup.callerAdd && zeroSetupOnReturn(r.info, r.fn, r.lit, r.setup.addCalls, ret) {
		return false
	}
	parameterSetup := r.setup.parameterPossible && !callbackOwnsDone(r.info, r.lit, r.done)
	return r.setup.callerAdd || parameterSetup || callbackSetupReaches(r.info, r.graph, r.lit, r.done.key, ret)
}

func zeroSetupOnReturn(info *types.Info, fn ast.Node, lit *ast.FuncLit, adds []*ast.CallExpr, ret *ast.ReturnStmt) bool {
	if len(adds) == 0 {
		return false
	}
	for _, add := range adds {
		if !zeroAddOnReturn(info, fn, lit, add, ret) {
			return false
		}
	}
	return true
}

func zeroAddOnReturn(info *types.Info, fn ast.Node, lit *ast.FuncLit, add *ast.CallExpr, ret *ast.ReturnStmt) bool {
	deltaObj, ok := addDeltaObject(info, add)
	if !ok || !flow.IsLocal(info, fn, deltaObj) {
		return false
	}
	for boolObj, required := range returnBoolConstraints(info, lit, ret) {
		if declaredInFunc(fn, boolObj) && stableBool(info, fn, boolObj) && zeroDeltaUnderBool(info, fn, deltaObj, boolObj, required) {
			return true
		}
	}
	return false
}

func addDeltaObject(info *types.Info, add *ast.CallExpr) (*types.Var, bool) {
	if add == nil {
		return nil, false
	}
	delta, ok := addDelta(info, add)
	if !ok {
		return nil, false
	}
	ident, ok := ast.Unparen(delta).(*ast.Ident)
	if !ok {
		return nil, false
	}
	obj, ok := info.Uses[ident].(*types.Var)
	return obj, ok
}

func returnBoolConstraints(info *types.Info, lit *ast.FuncLit, ret *ast.ReturnStmt) map[types.Object]bool {
	parents := nodeParents(lit)
	constraints := make(map[types.Object]bool)
	for cur, parent := ast.Node(ret), parents[ret]; parent != nil && cur != lit; cur, parent = parent, parents[parent] {
		ifstmt, ok := parent.(*ast.IfStmt)
		if !ok {
			continue
		}
		obj, required, ok := simpleBoolCondition(info, ifstmt.Cond)
		if !ok {
			continue
		}
		if cur == ifstmt.Else {
			required = !required
		} else if cur != ifstmt.Body {
			continue
		}
		if old, seen := constraints[obj]; seen && old != required {
			delete(constraints, obj)
			continue
		}
		constraints[obj] = required
	}
	return constraints
}

func nodeParents(root ast.Node) map[ast.Node]ast.Node {
	parents := make(map[ast.Node]ast.Node)
	ast.Walk(parentVisitor{parents: parents}, root)
	return parents
}

type parentVisitor struct {
	parent  ast.Node
	parents map[ast.Node]ast.Node
}

func (v parentVisitor) Visit(n ast.Node) ast.Visitor {
	if n == nil {
		return nil
	}
	v.parents[n] = v.parent
	return parentVisitor{parent: n, parents: v.parents}
}

func simpleBoolCondition(info *types.Info, expr ast.Expr) (types.Object, bool, bool) {
	inverted := false
	for {
		expr = ast.Unparen(expr)
		if not, ok := expr.(*ast.UnaryExpr); ok && not.Op == token.NOT {
			inverted = !inverted
			expr = not.X
			continue
		}
		break
	}
	ident, ok := expr.(*ast.Ident)
	if !ok {
		return nil, false, false
	}
	obj, ok := info.Uses[ident].(*types.Var)
	if !ok {
		return nil, false, false
	}
	basic, ok := obj.Type().Underlying().(*types.Basic)
	if !ok || basic.Kind() != types.Bool {
		return nil, false, false
	}
	return obj, !inverted, true
}

func declaredInFunc(fn ast.Node, obj types.Object) bool {
	return fn.Pos() <= obj.Pos() && obj.Pos() < fn.End()
}

func stableBool(info *types.Info, fn ast.Node, obj types.Object) bool {
	stable := true
	ast.Inspect(fn, func(n ast.Node) bool {
		if n == nil {
			return true
		}
		if mutatesObject(info, n, obj) || takesObjectAddress(info, n, obj) {
			stable = false
		}
		return stable
	})
	return stable
}

func mutatesObject(info *types.Info, n ast.Node, obj types.Object) bool {
	switch n := n.(type) {
	case *ast.AssignStmt:
		return assignMutatesObject(info, n, obj)
	case *ast.IncDecStmt:
		return exprObject(info, n.X) == obj
	case *ast.RangeStmt:
		return rangeWritesObject(info, n, obj)
	}
	return false
}

func rangeWritesObject(info *types.Info, r *ast.RangeStmt, obj types.Object) bool {
	return exprObject(info, r.Key) == obj || exprObject(info, r.Value) == obj
}

func assignMutatesObject(info *types.Info, assign *ast.AssignStmt, obj types.Object) bool {
	for _, lhs := range assign.Lhs {
		ident, ok := ast.Unparen(lhs).(*ast.Ident)
		if !ok {
			continue
		}
		if info.Uses[ident] == obj || (assign.Tok != token.DEFINE && info.Defs[ident] == obj) {
			return true
		}
	}
	return false
}

func exprObject(info *types.Info, expr ast.Expr) types.Object {
	ident, ok := ast.Unparen(expr).(*ast.Ident)
	if !ok {
		return nil
	}
	if obj := info.Uses[ident]; obj != nil {
		return obj
	}
	return info.Defs[ident]
}

func takesObjectAddress(info *types.Info, n ast.Node, obj types.Object) bool {
	unary, ok := n.(*ast.UnaryExpr)
	return ok && unary.Op == token.AND && exprObject(info, unary.X) == obj
}

func objectAddressTaken(info *types.Info, root ast.Node, obj types.Object) bool {
	taken := false
	ast.Inspect(root, func(n ast.Node) bool {
		if n == nil {
			return true
		}
		if takesObjectAddress(info, n, obj) {
			taken = true
		}
		return !taken
	})
	return taken
}

func zeroDeltaUnderBool(info *types.Info, fn ast.Node, deltaObj, boolObj types.Object, required bool) bool {
	if objectAddressTaken(info, fn, deltaObj) {
		return false
	}
	parents := nodeParents(fn)
	scan := deltaZeroScan{info: info, parents: parents, fn: fn, deltaObj: deltaObj, boolObj: boolObj, required: required}
	valid := true
	ast.Inspect(fn, func(n ast.Node) bool {
		if n == nil {
			return true
		}
		if !valid {
			return false
		}
		if scan.invalidWrite(n) {
			valid = false
		}
		return valid
	})
	return valid
}

type deltaZeroScan struct {
	info     *types.Info
	parents  map[ast.Node]ast.Node
	fn       ast.Node
	deltaObj types.Object
	boolObj  types.Object
	required bool
}

func (s deltaZeroScan) invalidWrite(n ast.Node) bool {
	if inc, ok := n.(*ast.IncDecStmt); ok {
		return exprObject(s.info, inc.X) == s.deltaObj
	}
	if r, ok := n.(*ast.RangeStmt); ok && rangeWritesObject(s.info, r, s.deltaObj) {
		return true
	}
	rhs, written, invalid := writtenValue(s.info, n, s.deltaObj)
	if invalid || !written {
		return invalid
	}
	value, isConstant := constantInt(s.info, rhs)
	if !isConstant || value < 0 {
		return true
	}
	return value > 0 && !writeExcludedUnderBool(s.info, s.parents, s.fn, n, s.boolObj, s.required)
}

func writeExcludedUnderBool(info *types.Info, parents map[ast.Node]ast.Node, fn, node ast.Node, boolObj types.Object, required bool) bool {
	boundary := innermostFunc(parents, fn, node)
	for cur, parent := node, parents[node]; parent != nil && cur != boundary; cur, parent = parent, parents[parent] {
		ifstmt, ok := parent.(*ast.IfStmt)
		if !ok {
			continue
		}
		obj, branchRequired, ok := simpleBoolCondition(info, ifstmt.Cond)
		if !ok || obj != boolObj {
			continue
		}
		if cur == ifstmt.Else {
			branchRequired = !branchRequired
		} else if cur != ifstmt.Body {
			continue
		}
		if branchRequired != required {
			return true
		}
	}
	return false
}

func innermostFunc(parents map[ast.Node]ast.Node, root, node ast.Node) ast.Node {
	for cur := node; cur != nil; cur = parents[cur] {
		switch cur.(type) {
		case *ast.FuncDecl, *ast.FuncLit:
			return cur
		}
		if cur == root {
			break
		}
	}
	return root
}

func writtenValue(info *types.Info, n ast.Node, obj types.Object) (ast.Expr, bool, bool) {
	switch n := n.(type) {
	case *ast.AssignStmt:
		return assignWrittenValue(info, n, obj)
	case *ast.ValueSpec:
		return specWrittenValue(info, n, obj)
	}
	return nil, false, false
}

func assignWrittenValue(info *types.Info, assign *ast.AssignStmt, obj types.Object) (ast.Expr, bool, bool) {
	unsupported := assign.Tok != token.ASSIGN && assign.Tok != token.DEFINE
	if unsupported || len(assign.Lhs) != len(assign.Rhs) {
		return nil, false, assignmentTouches(info, assign, obj)
	}
	for i, lhs := range assign.Lhs {
		if exprObject(info, lhs) == obj {
			return assign.Rhs[i], true, false
		}
	}
	return nil, false, false
}

func specWrittenValue(info *types.Info, spec *ast.ValueSpec, obj types.Object) (ast.Expr, bool, bool) {
	for i, name := range spec.Names {
		if info.Defs[name] != obj {
			continue
		}
		if len(spec.Values) == 0 {
			return nil, false, false
		}
		if len(spec.Values) != len(spec.Names) {
			return nil, false, true
		}
		return spec.Values[i], true, false
	}
	return nil, false, false
}

func assignmentTouches(info *types.Info, assign *ast.AssignStmt, obj types.Object) bool {
	for _, lhs := range assign.Lhs {
		ident, ok := ast.Unparen(lhs).(*ast.Ident)
		if ok && (info.Uses[ident] == obj || info.Defs[ident] == obj) {
			return true
		}
	}
	return false
}

func constantInt(info *types.Info, expr ast.Expr) (int64, bool) {
	value := info.Types[expr].Value
	if value == nil || value.Kind() != constant.Int {
		return 0, false
	}
	n, exact := constant.Int64Val(value)
	return n, exact
}

func callbackOwnsDone(info *types.Info, lit *ast.FuncLit, done doneCall) bool {
	parents := nodeParents(lit)
	owns := false
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		if owns {
			return false
		}
		if _, nested := n.(*ast.FuncLit); nested {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		k, _, same := wgKey(info, call, "Add")
		if !same || k != done.key || !possiblyPositiveAddArgument(info, call) {
			return true
		}
		stmt := surroundingStatement(parents, call)
		if stmt != nil && statementDominates(parents, stmt, done.node) {
			owns = true
			return false
		}
		return true
	})
	return owns
}

func surroundingStatement(parents map[ast.Node]ast.Node, node ast.Node) ast.Node {
	for cur := node; cur != nil; cur = parents[cur] {
		if _, ok := cur.(ast.Stmt); ok {
			return cur
		}
	}
	return nil
}

func laterCallbackLocal(info *types.Info, lit *ast.FuncLit, key flow.Key, ret *ast.ReturnStmt) bool {
	v, ok := key.Root.(*types.Var)
	return ok && flow.IsLocal(info, lit, v) && v.Pos() > ret.Pos()
}

func coversReturn(info *types.Info, n ast.Node, key flow.Key) bool {
	call := releaseCall(n)
	if call == nil {
		return false
	}
	if _, direct := n.(*ast.ExprStmt); direct && isEndingCall(info, call) {
		return true
	}
	if k, _, ok := wgKey(info, call, "Done"); ok {
		return k == key
	}
	for _, arg := range call.Args {
		if k, ok := flow.KeyOf(info, arg); ok && k == key {
			return true
		}
	}
	return false
}

func enclosingLoop(lit *ast.FuncLit, ret *ast.ReturnStmt) ast.Node {
	var best ast.Node
	var bestPos token.Pos
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		if n, ok := n.(*ast.ForStmt); ok {
			if n.Pos() <= ret.Pos() && ret.End() <= n.End() && n.Pos() > bestPos {
				best = n
				bestPos = n.Pos()
			}
			return true
		}
		if n, ok := n.(*ast.RangeStmt); ok {
			if n.Pos() <= ret.Pos() && ret.End() <= n.End() && n.Pos() > bestPos {
				best = n
				bestPos = n.Pos()
			}
		}
		return true
	})
	return best
}

func loopHasContinuingDone(info *types.Info, loop ast.Node, k flow.Key) bool {
	found := false
	ast.Inspect(loop, func(n ast.Node) bool {
		if found {
			return false
		}
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		list, ok := stmtList(n)
		if !ok {
			return true
		}
		if listContinuesDone(info, list, k) {
			found = true
			return false
		}
		return true
	})
	return found
}

func listContinuesDone(info *types.Info, list []ast.Stmt, k flow.Key) bool {
	for i, s := range list {
		if !stmtHasDone(info, s, k) {
			continue
		}
		if !followsExit(info, list[i+1:]) {
			return true
		}
	}
	return false
}

func stmtHasDone(info *types.Info, s ast.Stmt, k flow.Key) bool {
	found := false
	ast.Inspect(s, func(n ast.Node) bool {
		if found {
			return false
		}
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if ak, _, ok := wgKey(info, call, "Done"); ok && ak == k {
			found = true
			return false
		}
		return true
	})
	return found
}

func followsExit(info *types.Info, rest []ast.Stmt) bool {
	for _, s := range rest {
		u := unwrap(s)
		if _, ok := u.(*ast.ReturnStmt); ok {
			return true
		}
		if b, ok := u.(*ast.BranchStmt); ok && (b.Tok == token.BREAK || b.Tok == token.GOTO) {
			return true
		}
		if call, ok := directCall(s); ok && isTestFail(info, call) {
			return true
		}
	}
	return false
}

func isEndingCall(info *types.Info, call *ast.CallExpr) bool {
	return isPanicCall(info, call) || isTestFail(info, call) || isExitCall(info, call)
}

func isPanicCall(info *types.Info, call *ast.CallExpr) bool {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok || id.Name != "panic" {
		return false
	}
	return info.ObjectOf(id) == types.Universe.Lookup("panic")
}

func isTestFail(info *types.Info, call *ast.CallExpr) bool {
	fn := typeutil.StaticCallee(info, call)
	if fn == nil {
		return false
	}
	pkg := fn.Pkg()
	if pkg == nil || pkg.Path() != "testing" {
		return false
	}
	switch fn.Name() {
	case "FailNow", "Fatal", "Fatalf", "Skip", "SkipNow", "Skipf":
		return true
	}
	return false
}

func isExitCall(info *types.Info, call *ast.CallExpr) bool {
	fn := typeutil.StaticCallee(info, call)
	if fn == nil || fn.Pkg() == nil {
		return false
	}
	switch fn.Pkg().Path() + "." + fn.Name() {
	case "os.Exit", "log.Fatal", "log.Fatalf", "log.Fatalln":
		return true
	}
	return false
}

func stmtList(n ast.Node) ([]ast.Stmt, bool) {
	switch n := n.(type) {
	case *ast.BlockStmt:
		return n.List, true
	case *ast.CaseClause:
		return n.Body, true
	case *ast.CommClause:
		return n.Body, true
	}
	return nil, false
}

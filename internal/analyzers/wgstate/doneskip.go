package wgstate

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"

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
			checkDoneskip(pass, fn, s.Site, s.Body, s.Group)
		}
	})
	return nil, nil
}

type doneCall struct {
	key  flow.Key
	text string
	pos  token.Pos
}

func checkDoneskip(pass *analysis.Pass, fn, site ast.Node, lit *ast.FuncLit, spawnGroup flow.Key) {
	dones := collectDones(pass.TypesInfo, lit)
	if len(dones) == 0 {
		return
	}
	g := flow.NewGraph(pass, lit)
	for _, d := range dones {
		setupKey := d.key
		if spawnGroup.Root != nil && callbackParameter(pass.TypesInfo, lit, d.key.Root) {
			setupKey = spawnGroup
		}
		spawnSetup := enclosingParameter(pass.TypesInfo, fn, setupKey.Root) || spawnSetupReaches(pass, fn, site, setupKey)
		checkRelease(pass, lit, g, d, spawnSetup)
	}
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

func spawnSetupReaches(pass *analysis.Pass, fn, site ast.Node, key flow.Key) bool {
	graph := flow.NewGraph(pass, fn)
	if graph == nil {
		return false
	}
	search := setupSearch{info: pass.TypesInfo, graph: graph, site: site, key: key, root: fn}
	ast.Inspect(fn, search.visit)
	return search.found
}

type setupSearch struct {
	info  *types.Info
	graph *flow.Graph
	site  ast.Node
	key   flow.Key
	root  ast.Node
	found bool
}

func (s *setupSearch) visit(n ast.Node) bool {
	if s.found {
		return false
	}
	if n != s.root {
		if _, nested := n.(*ast.FuncLit); nested {
			return false
		}
	}
	if call, ok := n.(*ast.CallExpr); ok && s.reachesSpawn(call) {
		s.found = true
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

// Keep the last possible release for each key, in first-seen order.
func collectDones(info *types.Info, lit *ast.FuncLit) []doneCall {
	indices := map[flow.Key]int{}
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
			if i, seen := indices[k]; seen {
				dones[i].pos = n.Pos()
			} else {
				indices[k] = len(dones)
				dones = append(dones, doneCall{k, text, n.Pos()})
			}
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

func checkRelease(pass *analysis.Pass, lit *ast.FuncLit, g *flow.Graph, d doneCall, spawnSetup bool) {
	info := pass.TypesInfo
	release := releaseContext{info: info, graph: g, lit: lit, done: d, spawnSetup: spawnSetup}
	transfer := func(n ast.Node, covered bool) bool {
		return covered || coversReturn(info, n, d.key)
	}
	// A release or registered defer must cover every incoming path.
	flow.Forward(g, false, transfer, func(a, b bool) bool { return a && b }, func(n ast.Node, covered bool) {
		ret, ok := n.(*ast.ReturnStmt)
		if !ok || !release.reportable(ret, covered) {
			return
		}
		if loop := enclosingLoop(lit, ret); loop != nil && loopHasContinuingDone(info, loop, d.key) {
			return
		}
		pass.Reportf(ret.Pos(), "this return skips %s.Done(), so any Wait on it blocks forever: defer the Done call", d.text)
	})
}

type releaseContext struct {
	info       *types.Info
	graph      *flow.Graph
	lit        *ast.FuncLit
	done       doneCall
	spawnSetup bool
}

func (r releaseContext) reportable(ret *ast.ReturnStmt, covered bool) bool {
	if covered || r.done.pos < ret.End() || laterCallbackLocal(r.info, r.lit, r.done.key, ret) {
		return false
	}
	return r.spawnSetup || callbackSetupReaches(r.info, r.graph, r.lit, r.done.key, ret)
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

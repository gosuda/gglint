package lockstate

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"

	"github.com/gosuda/gglint/internal/flow"
	"github.com/gosuda/gglint/internal/inspection"
)

func runDeferloop(pass *analysis.Pass) (any, error) {
	for cur := range inspection.Of(pass).Root().Preorder((*ast.FuncDecl)(nil), (*ast.FuncLit)(nil)) {
		checkDeferloop(pass, cur.Node())
	}
	return nil, nil
}

func checkDeferloop(pass *analysis.Pass, fn ast.Node) {
	g := flow.NewGraph(pass, fn)
	if g == nil {
		return
	}

	loops := flow.Loops(fn)
	for _, loop := range loops {
		for i := range loop.Body.List {
			checkLoopDefer(pass, g, loops, loop, i)
		}
	}
}

func checkLoopDefer(pass *analysis.Pass, g *flow.Graph, loops []flow.Loop, loop flow.Loop, i int) {
	ds, ok := loop.Body.List[i].(*ast.DeferStmt)
	if !ok {
		return
	}
	dk, dm, ok := mutexKey(pass.TypesInfo, ds.Call)
	if !ok {
		return
	}
	lockStmt, ok := loopLockStmt(pass, loop.Body.List[:i], dk, dm)
	if !ok {
		return
	}
	if !reachesSameLock(pass.TypesInfo, g, ds, lockStmt, dk) {
		return
	}
	skip := loopDeferSkips(pass, g, loops, loop, ds, dk)
	if skip {
		return
	}
	recv := recvText(pass.TypesInfo, ds.Call)
	pass.Reportf(ds.Call.Pos(), "the deferred unlock runs at function exit, so the second iteration locks %s while it is held: unlock at the end of each iteration", recv)
}

func loopDeferSkips(pass *analysis.Pass, g *flow.Graph, loops []flow.Loop, loop flow.Loop, site *ast.DeferStmt, key flow.Key) bool {
	outer, inner := flow.RepeatedLoops(pass.TypesInfo, loops, site, key.Root)
	scan := receiverReplacementScan{info: pass.TypesInfo, graph: g, key: key, site: site, intraRepeat: !loopCannotRepeatAfter(pass.TypesInfo, loop, site)}
	return inner.Body == nil || scan.replaced(outer, loop) || scan.replaced(inner, loop) || loopUnlocks(pass, loop.Body.List, key)
}

// After a break, the only path back to the lock may run through an outer
// loop that declares a new receiver or replaces one of its fields.
func reachesSameLock(info *types.Info, g *flow.Graph, from, to ast.Stmt, key flow.Key) bool {
	decl := key.Root.Pos()
	return g.Reaches(from, to, func(n ast.Node) bool {
		return ((n.Pos() <= decl && decl < n.End()) && freshMutexDecl(info, n, key)) || flow.Assigns(info, n, key)
	})
}

func freshMutexDecl(info *types.Info, n ast.Node, key flow.Key) bool {
	fresh := false
	ast.Inspect(n, func(x ast.Node) bool {
		if fresh {
			return false
		}
		switch x := x.(type) {
		case *ast.AssignStmt:
			fresh = freshAssignStorage(info, x.Lhs, x.Rhs, key)
		case *ast.ValueSpec:
			fresh = freshAssignStorage(info, identExprs(x.Names), x.Values, key) || freshZeroStorage(info, x, key)
		}
		return !fresh
	})
	return fresh
}

func freshAssignStorage(info *types.Info, lhs, rhs []ast.Expr, key flow.Key) bool {
	for i, target := range lhs {
		if !declaresRoot(info, target, key) && !replacesTarget(info, target, key) {
			continue
		}
		if isMutexValue(info.TypeOf(target)) {
			return true
		}
		if i < len(rhs) && freshMutexInitializer(info, rhs[i], target, key) {
			return true
		}
	}
	return false
}

func replacesTarget(info *types.Info, target ast.Expr, key flow.Key) bool {
	k, ok := flow.KeyOf(info, target)
	return ok && k.Root == key.Root && (k.Path == key.Path || strings.HasPrefix(key.Path, k.Path+"."))
}

func freshZeroStorage(info *types.Info, spec *ast.ValueSpec, key flow.Key) bool {
	if len(spec.Values) != 0 {
		return false
	}
	for _, id := range spec.Names {
		if declaresRoot(info, id, key) && freshMutexAtPath(info.TypeOf(id), key.Path) {
			return true
		}
	}
	return false
}

// freshMutexAtPath reports whether a zero value of root owns fresh storage
// for the receiver path. Every step must be a by-value field: a pointer field
// can still name shared mutex storage even when its containing struct is new.
func freshMutexAtPath(root types.Type, path string) bool {
	if path == "" {
		return isMutexValue(root)
	}
	current := types.Unalias(root)
	for name := range strings.SplitSeq(strings.TrimPrefix(path, "."), ".") {
		st, ok := current.Underlying().(*types.Struct)
		if !ok {
			return false
		}
		field := structField(st, name)
		if field == nil {
			return false
		}
		current = types.Unalias(field.Type())
		if _, pointer := current.Underlying().(*types.Pointer); pointer {
			return false
		}
	}
	return isMutexValue(current)
}

func structField(st *types.Struct, name string) *types.Var {
	for field := range st.Fields() {
		if field.Name() == name {
			return field
		}
	}
	return nil
}

func freshMutexInitializer(info *types.Info, rhs, target ast.Expr, key flow.Key) bool {
	written, ok := flow.KeyOf(info, target)
	if !ok {
		if id, isIdent := ast.Unparen(target).(*ast.Ident); isIdent {
			if v, isVar := info.Defs[id].(*types.Var); isVar {
				written, ok = flow.Key{Root: v}, true
			}
		}
	}
	if !ok || written.Root != key.Root {
		return false
	}
	remainder, ok := receiverPathRemainder(written.Path, key.Path)
	if !ok {
		return false
	}
	if remainder != "" {
		return initializerPathFreshMutex(info, rhs, strings.Split(remainder, "."))
	}
	return directFreshMutexInitializer(info, rhs)
}

func receiverPathRemainder(base, full string) (string, bool) {
	if base == full {
		return "", true
	}
	if base == "" {
		return strings.CutPrefix(full, ".")
	}
	if rest, ok := strings.CutPrefix(full, base+"."); ok {
		return rest, true
	}
	return "", false
}

func initializerPathFreshMutex(info *types.Info, rhs ast.Expr, path []string) bool {
	current := ast.Unparen(rhs)
	if call, ok := current.(*ast.CallExpr); ok && freshStorageNew(info, call) {
		return freshMutexAtPath(info.TypeOf(call.Args[0]), strings.Join(path, "."))
	}
	for i, name := range path {
		if unary, ok := current.(*ast.UnaryExpr); ok && unary.Op == token.AND {
			current = ast.Unparen(unary.X)
		}
		lit, ok := current.(*ast.CompositeLit)
		if !ok {
			return false
		}
		if next := compositeInitializerField(info, lit, name); next != nil {
			current = ast.Unparen(next)
			continue
		}
		field := initializerFieldType(info.TypeOf(lit), name)
		if field == nil {
			return false
		}
		return freshMutexAtPath(field, strings.Join(path[i+1:], "."))
	}
	return directFreshMutexInitializer(info, current)
}

func freshStorageNew(info *types.Info, call *ast.CallExpr) bool {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok || len(call.Args) != 1 {
		return false
	}
	b, ok := info.Uses[id].(*types.Builtin)
	return ok && b.Name() == "new"
}

func compositeInitializerField(info *types.Info, lit *ast.CompositeLit, name string) ast.Expr {
	position := initializerFieldPosition(info.TypeOf(lit), name)
	for i, element := range lit.Elts {
		if kv, ok := element.(*ast.KeyValueExpr); ok {
			if id, ok := ast.Unparen(kv.Key).(*ast.Ident); ok && id.Name == name {
				return kv.Value
			}
			continue
		}
		if i == position {
			return element
		}
	}
	return nil
}

func initializerFieldPosition(t types.Type, name string) int {
	st, ok := types.Unalias(t).Underlying().(*types.Struct)
	if !ok {
		return -1
	}
	for i := range st.NumFields() {
		if st.Field(i).Name() == name {
			return i
		}
	}
	return -1
}

func initializerFieldType(t types.Type, name string) types.Type {
	st, ok := types.Unalias(t).Underlying().(*types.Struct)
	if !ok {
		return nil
	}
	for field := range st.Fields() {
		if field.Name() == name {
			return field.Type()
		}
	}
	return nil
}

func directFreshMutexInitializer(info *types.Info, rhs ast.Expr) bool {
	switch x := ast.Unparen(rhs).(type) {
	case *ast.CallExpr:
		return freshMutexNew(info, x)
	case *ast.UnaryExpr:
		return freshMutexAddress(info, x)
	case *ast.CompositeLit:
		return isMutexValue(info.TypeOf(x))
	}
	return false
}

func freshMutexNew(info *types.Info, call *ast.CallExpr) bool {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok || len(call.Args) != 1 {
		return false
	}
	b, ok := info.Uses[id].(*types.Builtin)
	return ok && b.Name() == "new" && isMutexValue(info.TypeOf(call.Args[0]))
}

func freshMutexAddress(info *types.Info, u *ast.UnaryExpr) bool {
	lit, ok := ast.Unparen(u.X).(*ast.CompositeLit)
	return u.Op == token.AND && ok && isMutexValue(info.TypeOf(lit))
}

func isMutexValue(t types.Type) bool {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj() == nil || n.Obj().Pkg() == nil {
		return false
	}
	return n.Obj().Pkg().Path() == "sync" && (n.Obj().Name() == "Mutex" || n.Obj().Name() == "RWMutex")
}

type receiverReplacementScan struct {
	info        *types.Info
	graph       *flow.Graph
	key         flow.Key
	site        ast.Stmt
	intraRepeat bool
}

func (scan receiverReplacementScan) replaced(loop, lockLoop flow.Loop) bool {
	if loop.Body == nil {
		return false
	}
	sameLoop := loop.Stmt == lockLoop.Stmt
	if !sameLoop && scan.intraRepeat {
		return false
	}
	if scan.guaranteedReplacement(loop) {
		return true
	}
	replacements := scan.bodyReplacements(loop)
	if len(replacements) == 0 {
		return false
	}
	if !sameLoop {
		return scan.dominatesLock(replacements)
	}
	return scan.unavoidableInLoop(replacements)
}

func (scan receiverReplacementScan) guaranteedReplacement(loop flow.Loop) bool {
	if headerDeclares(scan.info, loop.Stmt, scan.key) {
		return true
	}
	f, isFor := loop.Stmt.(*ast.ForStmt)
	return isFor && f.Post != nil && directFreshReplacement(scan.info, f.Post, scan.key)
}

func (scan receiverReplacementScan) bodyReplacements(loop flow.Loop) []ast.Node {
	var replacements []ast.Node
	for _, st := range loop.Body.List {
		if directFreshReplacement(scan.info, st, scan.key) {
			replacements = append(replacements, st)
		}
	}
	return replacements
}

func (scan receiverReplacementScan) dominatesLock(replacements []ast.Node) bool {
	for _, replacement := range replacements {
		if scan.graph.Dominates(replacement, scan.site) {
			return true
		}
	}
	return false
}

func (scan receiverReplacementScan) unavoidableInLoop(replacements []ast.Node) bool {
	avoid := func(n ast.Node) bool {
		for _, replacement := range replacements {
			if scan.graph.SameNode(n, replacement) {
				return true
			}
		}
		return false
	}
	return !scan.graph.Reaches(scan.site, scan.site, avoid)
}

func loopCannotRepeatAfter(info *types.Info, loop flow.Loop, site ast.Stmt) bool {
	_, once := rangeBoundsForLoop(info, loop)
	if once {
		return true
	}
	seen := false
	for _, st := range loop.Body.List {
		if st == site {
			seen = true
			continue
		}
		if !seen {
			continue
		}
		branch, ok := st.(*ast.BranchStmt)
		if ok && branch.Tok == token.BREAK && branch.Label == nil {
			return true
		}
		return false
	}
	return false
}

func rangeBoundsForLoop(info *types.Info, loop flow.Loop) (empty, once bool) {
	r, ok := loop.Stmt.(*ast.RangeStmt)
	if !ok {
		return false, false
	}
	return flow.RangeBounds(info, r)
}

func directFreshReplacement(info *types.Info, st ast.Stmt, key flow.Key) bool {
	switch st := st.(type) {
	case *ast.AssignStmt:
		return freshAssignStorage(info, st.Lhs, st.Rhs, key)
	case *ast.DeclStmt:
		gd, ok := st.Decl.(*ast.GenDecl)
		if !ok {
			return false
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if ok && (freshAssignStorage(info, identExprs(vs.Names), vs.Values, key) || freshZeroStorage(info, vs, key)) {
				return true
			}
		}
	}
	return false
}

func headerDeclares(info *types.Info, loop ast.Node, key flow.Key) bool {
	switch n := loop.(type) {
	case *ast.RangeStmt:
		return declaresRoot(info, n.Key, key) || declaresRoot(info, n.Value, key)
	case *ast.ForStmt:
		return initDeclaresRoot(info, n.Init, key)
	}
	return false
}

func declaresRoot(info *types.Info, e ast.Expr, key flow.Key) bool {
	id, ok := e.(*ast.Ident)
	if !ok || id.Name == "_" {
		return false
	}
	if v, ok := info.Defs[id]; ok {
		return v == key.Root
	}
	return info.Uses[id] == key.Root
}

func initDeclaresRoot(info *types.Info, init ast.Stmt, key flow.Key) bool {
	switch n := init.(type) {
	case *ast.AssignStmt:
		return lhsDeclaresRoot(info, n.Lhs, key)
	case *ast.DeclStmt:
		return declDeclaresRoot(info, n.Decl, key)
	}
	return false
}

func lhsDeclaresRoot(info *types.Info, lhs []ast.Expr, key flow.Key) bool {
	for _, e := range lhs {
		if declaresRoot(info, e, key) {
			return true
		}
	}
	return false
}

func declDeclaresRoot(info *types.Info, d ast.Decl, key flow.Key) bool {
	gd, ok := d.(*ast.GenDecl)
	if !ok {
		return false
	}
	for _, spec := range gd.Specs {
		if vs, ok := spec.(*ast.ValueSpec); ok && lhsDeclaresRoot(info, identExprs(vs.Names), key) {
			return true
		}
	}
	return false
}

func identExprs(ids []*ast.Ident) []ast.Expr {
	out := make([]ast.Expr, 0, len(ids))
	for _, id := range ids {
		out = append(out, id)
	}
	return out
}

func matchLock(deferMethod string) string {
	if deferMethod == methodUnlock {
		return methodLock
	}
	if deferMethod == methodRUnlock {
		return methodRLock
	}
	return ""
}

func loopLockStmt(pass *analysis.Pass, before []ast.Stmt, key flow.Key, deferMethod string) (ast.Stmt, bool) {
	want := matchLock(deferMethod)
	if want == "" {
		return nil, false
	}
	for _, st := range before {
		if stmtIsLock(pass, st, key, want) {
			return st, true
		}
	}
	return nil, false
}

func stmtIsLock(pass *analysis.Pass, st ast.Stmt, key flow.Key, want string) bool {
	es, ok := st.(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := ast.Unparen(es.X).(*ast.CallExpr)
	if !ok {
		return false
	}
	k, m, ok := mutexKey(pass.TypesInfo, call)
	return ok && k == key && m == want
}

func loopUnlocks(pass *analysis.Pass, list []ast.Stmt, key flow.Key) bool {
	for _, st := range list {
		if stmtIsLock(pass, st, key, methodUnlock) || stmtIsLock(pass, st, key, methodRUnlock) {
			return true
		}
	}
	return false
}

func runTrylock(pass *analysis.Pass) (any, error) {
	for cur := range inspection.Of(pass).Root().Preorder((*ast.FuncDecl)(nil), (*ast.FuncLit)(nil)) {
		checkTrylock(pass, cur.Node())
	}
	return nil, nil
}

func checkTrylock(pass *analysis.Pass, fn ast.Node) {
	var fnLit *ast.FuncLit
	if l, ok := fn.(*ast.FuncLit); ok {
		fnLit = l
	}
	ast.Inspect(fn, func(n ast.Node) bool {
		if l, ok := n.(*ast.FuncLit); ok && l != fnLit {
			return false
		}
		switch n := n.(type) {
		case *ast.ExprStmt:
			checkTryExpr(pass, n.X)
		case *ast.AssignStmt:
			checkTryBindings(pass, n.Lhs, n.Rhs)
		case *ast.ValueSpec:
			checkTryBindings(pass, identExprs(n.Names), n.Values)
		case *ast.DeferStmt:
			checkTryExpr(pass, n.Call)
		case *ast.GoStmt:
			checkTryExpr(pass, n.Call)
		}
		return true
	})
}

func checkTryExpr(pass *analysis.Pass, expr ast.Expr) {
	call, m, recv, ok := tryCall(pass.TypesInfo, expr)
	if !ok {
		return
	}
	pass.Reportf(call.Pos(), "the result of %s.%s is dropped, so the code below runs whether or not the lock was taken: branch on the result, or call %s.%s", recv, m, recv, lockForTry(m))
}

func checkTryBindings(pass *analysis.Pass, lhs, rhs []ast.Expr) {
	if len(lhs) != len(rhs) {
		return
	}
	for i, dest := range lhs {
		if id, ok := ast.Unparen(dest).(*ast.Ident); ok && id.Name == "_" {
			checkTryExpr(pass, rhs[i])
		}
	}
}

func tryCall(info *types.Info, e ast.Expr) (call *ast.CallExpr, method, recv string, ok bool) {
	call, ok = ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return nil, "", "", false
	}
	var m string
	var k flow.Key
	k, m, ok = mutexKey(info, call)
	if !ok || k.Root == nil {
		return nil, "", "", false
	}
	if m != methodTryLock && m != methodTryRLock {
		return nil, "", "", false
	}
	return call, m, recvText(info, call), true
}

func lockForTry(m string) string {
	if m == methodTryRLock {
		return methodRLock
	}
	return methodLock
}

func runSelfcopy(pass *analysis.Pass) (any, error) {
	for cur := range inspection.Of(pass).Root().Preorder((*ast.FuncDecl)(nil)) {
		checkSelfcopy(pass, cur.Node())
	}
	return nil, nil
}

func checkSelfcopy(pass *analysis.Pass, fn ast.Node) {
	fd, ok := fn.(*ast.FuncDecl)
	if !ok {
		return
	}
	rv, ok := valueRecv(pass.TypesInfo, fd)
	if !ok {
		return
	}
	ast.Inspect(fn, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		checkSelfcopyCall(pass, rv, call)
		return true
	})
}

func valueRecv(info *types.Info, fd *ast.FuncDecl) (*types.Var, bool) {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return nil, false
	}
	f := fd.Recv.List[0]
	if _, ok := f.Type.(*ast.StarExpr); ok {
		return nil, false
	}
	if len(f.Names) == 0 {
		return nil, false
	}
	v, ok := info.Defs[f.Names[0]].(*types.Var)
	if !ok {
		return nil, false
	}
	return v, true
}

func checkSelfcopyCall(pass *analysis.Pass, rv *types.Var, call *ast.CallExpr) {
	k, m, ok := mutexKey(pass.TypesInfo, call)
	if !ok {
		return
	}
	if m != methodLock && m != methodRLock {
		return
	}
	if k.Root != rv {
		return
	}
	if pathHasPointer(rv.Type(), k.Path) {
		return
	}
	recv := recvText(pass.TypesInfo, call)
	pass.Reportf(call.Pos(), "this method has a value receiver, so it locks a copy of %s: other callers are not excluded, and a caller that already holds the lock makes this Lock wait forever: use a pointer receiver", recv)
}

func pathHasPointer(root types.Type, path string) bool {
	cur := root
	for part := range strings.SplitSeq(path, ".") {
		if part == "" {
			continue
		}
		ft, ok := fieldType(cur, part)
		if !ok {
			return true
		}
		if _, ok := ft.Underlying().(*types.Pointer); ok {
			return true
		}
		cur = ft
	}
	return false
}

func fieldType(cur types.Type, name string) (types.Type, bool) {
	st, ok := cur.Underlying().(*types.Struct)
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

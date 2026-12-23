package errdrop

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/ctrlflow"
	"golang.org/x/tools/go/ast/inspector"
	"golang.org/x/tools/go/cfg"
	"golang.org/x/tools/go/types/typeutil"

	"github.com/gosuda/gglint/internal/flow"
)

type verdictMemo struct {
	fn    inspector.Cursor
	first map[*ast.CallExpr]*cfg.Block
	pred  map[*cfg.Block]*cfg.Block
}

// Index only the first statement of each block. An intervening statement
// could replace the reader, overwrite a result or consume buffered input.
func (m *verdictMemo) indexReaderBlocks(pass *analysis.Pass) {
	m.first = make(map[*ast.CallExpr]*cfg.Block)
	m.pred = make(map[*cfg.Block]*cfg.Block)
	graphs, ok := pass.ResultOf[ctrlflow.Analyzer].(*ctrlflow.CFGs)
	if !ok {
		return
	}
	var graph *cfg.CFG
	switch fn := m.fn.Node().(type) {
	case *ast.FuncDecl:
		graph = graphs.FuncDecl(fn)
	case *ast.FuncLit:
		graph = graphs.FuncLit(fn)
	}
	if graph == nil {
		return
	}
	for _, b := range graph.Blocks {
		if b.Live {
			m.indexBlock(b)
		}
	}
}

func (m *verdictMemo) indexBlock(b *cfg.Block) {
	if len(b.Nodes) > 0 {
		if expr, ok := b.Nodes[0].(*ast.ExprStmt); ok {
			m.first[callOf(expr.X)] = b
		}
	}
	for _, next := range b.Succs {
		if _, seen := m.pred[next]; seen {
			m.pred[next] = nil
		} else {
			m.pred[next] = b
		}
	}
}

type readRequirement struct {
	recv   flow.Key
	method string
	count  int64
}

func methodReceiverKey(info *types.Info, sel *ast.SelectorExpr) (flow.Key, bool) {
	key, ok := flow.KeyOf(info, sel.X)
	if !ok {
		return flow.Key{}, false
	}
	selection := info.Selections[sel]
	if selection == nil || selection.Kind() != types.MethodVal {
		return flow.Key{}, false
	}
	path, ok := embeddedFieldPath(selection.Recv(), selection.Index())
	if !ok {
		return flow.Key{}, false
	}
	if path != "" {
		key.Path += "." + path
	}
	return key, true
}

func embeddedFieldPath(recv types.Type, index []int) (string, bool) {
	if len(index) <= 1 {
		return "", true
	}
	path := ""
	typ := recv
	for _, i := range index[:len(index)-1] {
		st, ok := derefType(typ).Underlying().(*types.Struct)
		if !ok || i < 0 || i >= st.NumFields() {
			return "", false
		}
		field := st.Field(i)
		if path != "" {
			path += "."
		}
		path += field.Name()
		typ = field.Type()
	}
	return path, true
}

func derefType(typ types.Type) types.Type {
	for {
		ptr, ok := types.Unalias(typ).(*types.Pointer)
		if !ok {
			return typ
		}
		typ = ptr.Elem()
	}
}

const peekMethod = "Peek"

func readBefore(pass *analysis.Pass, call *ast.CallExpr) (readRequirement, bool) {
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || pass.TypesInfo.Selections[sel] == nil {
		return readRequirement{}, false
	}
	key, ok := methodReceiverKey(pass.TypesInfo, sel)
	if !ok {
		return readRequirement{}, false
	}
	switch sel.Sel.Name {
	case "UnreadByte":
		return readRequirement{recv: key, method: "ReadByte"}, len(call.Args) == 0
	case "UnreadRune":
		return readRequirement{recv: key, method: "ReadRune"}, len(call.Args) == 0
	case "Discard":
		return discardRequirement(pass, sel.X, call.Args, key)
	}
	return readRequirement{}, false
}

func discardRequirement(pass *analysis.Pass, recv ast.Expr, args []ast.Expr, key flow.Key) (readRequirement, bool) {
	if len(args) != 1 || !isBufioReader(pass, recv) {
		return readRequirement{}, false
	}
	n, valid := constIntArg(pass, args[0])
	return readRequirement{recv: key, method: peekMethod, count: n}, valid && n >= 0
}

// Walk back through side-effect-free if conditions. Stop at a join or
// another statement. The unique incoming edge gives the condition's truth
// value, including the fallthrough after an early return on failure.
func (m *verdictMemo) checkedRead(pass *analysis.Pass, call *ast.CallExpr) bool {
	need, ok := readBefore(pass, call)
	if !ok {
		return false
	}
	if m.pred == nil {
		m.indexReaderBlocks(pass)
	}
	for b := m.first[call]; b != nil; b = m.pred[b] {
		prev := m.pred[b]
		cond := readCondition(pass.TypesInfo, prev)
		if cond == nil {
			return false
		}
		if n := len(prev.Nodes); n >= 2 {
			as, ok := prev.Nodes[n-2].(*ast.AssignStmt)
			return ok && need.matches(pass, as) && need.proven(pass, as, cond, prev.Succs[0] == b)
		}
	}
	return false
}

func readCondition(info *types.Info, b *cfg.Block) ast.Expr {
	if b == nil || len(b.Succs) != 2 || b.Succs[0].Kind != cfg.KindIfThen {
		return nil
	}
	branch, ok := b.Succs[0].Stmt.(*ast.IfStmt)
	if !ok || !pureReadCondition(info, branch.Cond) {
		return nil
	}
	return branch.Cond
}

func pureReadCondition(info *types.Info, cond ast.Expr) bool {
	for node := range ast.Preorder(cond) {
		call, ok := node.(*ast.CallExpr)
		if !ok || info.Types[call.Fun].IsType() {
			continue
		}
		if typeutil.Callee(info, call) != types.Universe.Lookup("len") && !isBytesEqual(info, call) {
			return false
		}
	}
	return true
}

func (r readRequirement) matches(pass *analysis.Pass, as *ast.AssignStmt) bool {
	if len(as.Rhs) != 1 || len(as.Lhs) < 2 {
		return false
	}
	call := callOf(as.Rhs[0])
	if call == nil {
		return false
	}
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != r.method {
		return false
	}
	key, ok := r.receiverKey(pass, sel)
	return ok && key == r.recv && r.matchesCount(pass, call.Args)
}

func (r readRequirement) receiverKey(pass *analysis.Pass, sel *ast.SelectorExpr) (flow.Key, bool) {
	key, ok := methodReceiverKey(pass.TypesInfo, sel)
	if ok && key != r.recv {
		key = forwardedMethodReceiverKey(pass, sel, key)
	}
	return key, ok
}

// forwardedMethodReceiverKey canonicalizes an override that is a direct
// forwarding method. A wrapper can define ReadByte while inheriting
// UnreadByte from the same embedded reader; without this, the promoted
// methods receive different keys even though both operations use that reader.
func forwardedMethodReceiverKey(pass *analysis.Pass, sel *ast.SelectorExpr, key flow.Key) flow.Key {
	selection := pass.TypesInfo.Selections[sel]
	if selection == nil || selection.Kind() != types.MethodVal || len(selection.Index()) != 1 {
		return key
	}
	fn, forward, ok := directForwardingMethod(pass, selection.Obj(), sel.Sel.Name)
	if !ok {
		return key
	}
	recv := receiverObject(pass.TypesInfo, fn)
	forwardKey, ok := methodReceiverKey(pass.TypesInfo, forward)
	if !ok || forwardKey.Root != recv {
		return key
	}
	if !forwardingSharesStorage(pass.TypesInfo, fn, forward) {
		return key
	}
	key.Path += forwardKey.Path
	return key
}

func forwardingSharesStorage(info *types.Info, fn *ast.FuncDecl, forward *ast.SelectorExpr) bool {
	if recv, ok := receiverObject(info, fn).(*types.Var); ok && sharesMemory(recv.Type()) {
		return true
	}
	if expressionSharesMemory(info, forward.X) {
		return true
	}
	selection := info.Selections[forward]
	if selection == nil {
		return false
	}
	return selectionSharesMemory(selection)
}

func expressionSharesMemory(info *types.Info, expr ast.Expr) bool {
	for {
		if sharesMemory(info.TypeOf(expr)) {
			return true
		}
		sel, ok := ast.Unparen(expr).(*ast.SelectorExpr)
		if !ok {
			return false
		}
		expr = sel.X
	}
}

func selectionSharesMemory(selection *types.Selection) bool {
	typ := selection.Recv()
	if sharesMemory(typ) {
		return true
	}
	index := selection.Index()
	for _, i := range index[:max(len(index)-1, 0)] {
		st, ok := derefType(typ).Underlying().(*types.Struct)
		if !ok || i < 0 || i >= st.NumFields() {
			return false
		}
		typ = st.Field(i).Type()
		if sharesMemory(typ) {
			return true
		}
	}
	return false
}

func sharesMemory(typ types.Type) bool {
	if typ == nil {
		return false
	}
	switch types.Unalias(typ).Underlying().(type) {
	case *types.Pointer, *types.Interface:
		return true
	}
	return false
}

func directForwardingMethod(pass *analysis.Pass, method types.Object, name string) (*ast.FuncDecl, *ast.SelectorExpr, bool) {
	for _, file := range pass.Files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || pass.TypesInfo.Defs[fn.Name] != method {
				continue
			}
			forward, ok := directForward(fn, name)
			return fn, forward, ok
		}
	}
	return nil, nil, false
}

func directForward(fn *ast.FuncDecl, name string) (*ast.SelectorExpr, bool) {
	if fn.Body == nil || len(fn.Body.List) != 1 {
		return nil, false
	}
	ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return nil, false
	}
	call, ok := ast.Unparen(ret.Results[0]).(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return nil, false
	}
	forward, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	return forward, ok && forward.Sel.Name == name
}

func receiverObject(info *types.Info, fn *ast.FuncDecl) types.Object {
	if fn.Recv == nil || len(fn.Recv.List) == 0 || len(fn.Recv.List[0].Names) == 0 {
		return nil
	}
	return info.Defs[fn.Recv.List[0].Names[0]]
}

func (r readRequirement) matchesCount(pass *analysis.Pass, args []ast.Expr) bool {
	if r.method != peekMethod {
		return len(args) == 0
	}
	if len(args) != 1 {
		return false
	}
	n, valid := constIntArg(pass, args[0])
	return valid && n >= r.count
}

func (r readRequirement) proven(pass *analysis.Pass, as *ast.AssignStmt, cond ast.Expr, truth bool) bool {
	switch e := ast.Unparen(cond).(type) {
	case *ast.UnaryExpr:
		return e.Op == token.NOT && r.proven(pass, as, e.X, !truth)
	case *ast.BinaryExpr:
		if conjunctive(e.Op, truth) {
			return r.proven(pass, as, e.X, truth) || r.proven(pass, as, e.Y, truth)
		}
		if provesReadSuccess(pass, as, e, truth) {
			return true
		}
	}
	if r.method != peekMethod {
		return false
	}
	return enoughBytes(pass, cond, truth, varOfIdent(pass, as.Lhs[0]), r.count)
}

func conjunctive(op token.Token, truth bool) bool {
	return truth && op == token.LAND || !truth && op == token.LOR
}

func provesReadSuccess(pass *analysis.Pass, as *ast.AssignStmt, cond *ast.BinaryExpr, truth bool) bool {
	if (truth && cond.Op != token.EQL) || (!truth && cond.Op != token.NEQ) {
		return false
	}
	errVar := varOfIdent(pass, as.Lhs[len(as.Lhs)-1])
	return errVar != nil && isError(errVar.Type()) && nilComparedVar(pass, cond) == errVar
}

func enoughBytes(pass *analysis.Pass, cond ast.Expr, truth bool, buf *types.Var, need int64) bool {
	if buf == nil {
		return false
	}
	switch e := ast.Unparen(cond).(type) {
	case *ast.CallExpr:
		if !truth || !isBytesEqual(pass.TypesInfo, e) {
			return false
		}
		return matchesBytes(pass, e.Args[0], e.Args[1], buf, need) ||
			matchesBytes(pass, e.Args[1], e.Args[0], buf, need)
	case *ast.BinaryExpr:
		op, operand, ok := bufferComparison(pass, e, buf)
		if !ok {
			return false
		}
		n, ok := constIntArg(pass, operand)
		return ok && sufficientSize(op, truth, n, need)
	}
	return false
}

func bufferComparison(pass *analysis.Pass, expr *ast.BinaryExpr, buf *types.Var) (token.Token, ast.Expr, bool) {
	if isBufLen(pass, expr.X, buf) {
		return expr.Op, expr.Y, true
	}
	if isBufLen(pass, expr.Y, buf) {
		return reverseComparison(expr.Op), expr.X, true
	}
	return token.ILLEGAL, nil, false
}

func reverseComparison(op token.Token) token.Token {
	if op == token.LSS {
		return token.GTR
	}
	if op == token.LEQ {
		return token.GEQ
	}
	if op == token.GTR {
		return token.LSS
	}
	if op == token.GEQ {
		return token.LEQ
	}
	return op
}

func sufficientSize(op token.Token, truth bool, n, need int64) bool {
	if truth {
		if op == token.GTR {
			return n >= need-1
		}
		return (op == token.EQL || op == token.GEQ) && n >= need
	}
	if op == token.LEQ {
		return n >= need-1
	}
	return (op == token.NEQ || op == token.LSS) && n >= need
}

func isBufLen(pass *analysis.Pass, expr ast.Expr, buf *types.Var) bool {
	call := callOf(expr)
	return call != nil && len(call.Args) == 1 && typeutil.Callee(pass.TypesInfo, call) == types.Universe.Lookup("len") &&
		varOfIdent(pass, call.Args[0]) == buf
}

func isBytesEqual(info *types.Info, call *ast.CallExpr) bool {
	fn := typeutil.StaticCallee(info, call)
	return len(call.Args) == 2 && fn != nil && fn.FullName() == "bytes.Equal"
}

func matchesBytes(pass *analysis.Pass, first, second ast.Expr, buf *types.Var, need int64) bool {
	if varOfIdent(pass, first) != buf {
		return false
	}
	conv := callOf(bytePattern(pass, second))
	if conv == nil || len(conv.Args) != 1 || !pass.TypesInfo.Types[conv.Fun].IsType() {
		return false
	}
	v := pass.TypesInfo.Types[conv.Args[0]].Value
	return v != nil && v.Kind() == constant.String && int64(len(constant.StringVal(v))) >= need
}

// A package variable such as net/http's singleCRLF can stand for a
// literal if this comparison is its only use and it is unexported.
func bytePattern(pass *analysis.Pass, expr ast.Expr) ast.Expr {
	id, ok := ast.Unparen(expr).(*ast.Ident)
	if !ok {
		return expr
	}
	v, ok := pass.TypesInfo.Uses[id].(*types.Var)
	if !ok || v.Exported() || v.Parent() != pass.Pkg.Scope() || !soleUse(pass.TypesInfo, v, id) {
		return expr
	}
	for _, decl := range pass.TypesInfo.InitOrder {
		if len(decl.Lhs) == 1 && decl.Lhs[0] == v {
			return decl.Rhs
		}
	}
	return expr
}

func soleUse(info *types.Info, v *types.Var, id *ast.Ident) bool {
	for use, obj := range info.Uses {
		if obj == v && use != id {
			return false
		}
	}
	return true
}

func isBufioReader(pass *analysis.Pass, e ast.Expr) bool {
	ptr, ok := types.Unalias(pass.TypesInfo.TypeOf(e)).(*types.Pointer)
	if !ok {
		return false
	}
	named, ok := types.Unalias(ptr.Elem()).(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return false
	}
	return named.Obj().Pkg().Path() == "bufio" && named.Obj().Name() == "Reader"
}

func constIntArg(pass *analysis.Pass, e ast.Expr) (int64, bool) {
	v := pass.TypesInfo.Types[e].Value
	if v == nil || v.Kind() != constant.Int {
		return 0, false
	}
	d, exact := constant.Int64Val(v)
	if !exact {
		return 0, false
	}
	return d, true
}

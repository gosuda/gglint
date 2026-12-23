package wgstate

import (
	"go/ast"
	"go/types"
	"slices"

	"github.com/gosuda/gglint/internal/flow"
)

type receiverFlow struct {
	info          *types.Info
	files         []*ast.File
	lit           *ast.FuncLit
	graph         *flow.Graph
	parameter     flow.Key
	actual        groupIdentity
	current       receiverValue
	replacementAt *ast.AssignStmt
	env           map[types.Object]aliasBinding
	writes        map[types.Object][]ast.Node
}

type aliasBinding struct {
	identity groupIdentity
	at       *ast.AssignStmt
}

type receiverValue struct {
	identity  groupIdentity
	different bool
}

func newReceiverFlow(info *types.Info, files []*ast.File, lit *ast.FuncLit, graph *flow.Graph, parameter, actual flow.Key) *receiverFlow {
	actualIdentity, ok := definedReceiverIdentity(info, files, actual)
	if !ok {
		actualIdentity = groupIdentity{class: identityOpaque}
	}
	return &receiverFlow{
		info:      info,
		files:     files,
		lit:       lit,
		graph:     graph,
		parameter: parameter,
		actual:    actualIdentity,
		current:   receiverValue{identity: actualIdentity},
		env:       make(map[types.Object]aliasBinding),
		writes:    aliasWrites(info, lit),
	}
}

func (f *receiverFlow) applyAssignment(assign *ast.AssignStmt) {
	if len(assign.Lhs) != len(assign.Rhs) {
		if assignmentWritesKey(f.info, assign, f.parameter) {
			f.unknownReceiver()
		}
		return
	}
	values, known := f.assignmentValues(assign)
	writeValues, writeKnown := f.receiverWriteValues(assign, values, known)
	for i, lhs := range assign.Lhs {
		key, keyOK := flow.KeyOf(f.info, lhs)
		if keyOK && overlappingKey(key, f.parameter) {
			f.applyReceiverWrite(writeValues[i], writeKnown[i], assign)
			continue
		}
		f.rememberAlias(lhs, assign, values[i], known[i])
	}
}

func (f *receiverFlow) assignmentValues(assign *ast.AssignStmt) (values []groupIdentity, known []bool) {
	values = make([]groupIdentity, len(assign.Rhs))
	known = make([]bool, len(assign.Rhs))
	for i, rhs := range assign.Rhs {
		values[i], known[i] = f.identity(rhs, assign)
	}
	return values, known
}

func (f *receiverFlow) receiverWriteValues(assign *ast.AssignStmt, values []groupIdentity, known []bool) (writeValues []groupIdentity, writeKnown []bool) {
	writeValues = slices.Clone(values)
	writeKnown = slices.Clone(known)
	for i, lhs := range assign.Lhs {
		written, keyOK := flow.KeyOf(f.info, lhs)
		if !keyOK || !overlappingKey(written, f.parameter) || written == f.parameter {
			continue
		}
		writeValues[i], writeKnown[i] = f.projectedIdentity(assign.Rhs[i], written, values[i], known[i], assign)
	}
	return writeValues, writeKnown
}

func (f *receiverFlow) applyReceiverWrite(value groupIdentity, known bool, assign *ast.AssignStmt) {
	if !known {
		f.unknownReceiver()
		return
	}
	f.current = replacementReceiverValue(value, f.current, f.actual)
	if f.current.different {
		f.replacementAt = assign
	}
}

func (f *receiverFlow) replacementStableAt(done doneCall) bool {
	stable := true
	ast.Inspect(f.lit.Body, func(n ast.Node) bool {
		if !stable {
			return false
		}
		if _, nested := n.(*ast.FuncLit); nested {
			return false
		}
		stable = f.stableWriteAt(n, done.node)
		return stable
	})
	return stable
}

func (f *receiverFlow) stableWriteAt(n, done ast.Node) bool {
	switch write := n.(type) {
	case *ast.AssignStmt:
		return !assignmentWritesKey(f.info, write, f.parameter) || f.writeCoveredByReplacement(write, done) || assignmentPreservesReceiver(f.info, write, f.parameter) || f.assignmentProvenDistinct(write)
	case *ast.RangeStmt:
		return f.rangeTargetsStable(write, done)
	}
	return true
}

func (f *receiverFlow) rangeTargetsStable(write *ast.RangeStmt, done ast.Node) bool {
	for _, target := range rangeTargets(write) {
		key, ok := flow.KeyOf(f.info, target)
		if ok && overlappingKey(key, f.parameter) && !f.writeCoveredByReplacement(write, done) {
			return false
		}
	}
	return true
}

func (f *receiverFlow) writeCoveredByReplacement(write, done ast.Node) bool {
	if f.graph.Dominates(write, done) || !f.graph.Reaches(write, done, nil) {
		return true
	}
	if f.replacementAt == nil {
		return false
	}
	return !f.graph.Reaches(write, done, func(n ast.Node) bool {
		return f.graph.SameNode(n, f.replacementAt)
	})
}

func (f *receiverFlow) assignmentProvenDistinct(assign *ast.AssignStmt) bool {
	if len(assign.Lhs) != len(assign.Rhs) {
		return false
	}
	for i, lhs := range assign.Lhs {
		written, ok := flow.KeyOf(f.info, lhs)
		if !ok || !overlappingKey(written, f.parameter) {
			continue
		}
		rhs, ok := projectedAssignmentRHS(f.info, assign, i, written, f.parameter)
		if !ok {
			return false
		}
		identity, known := f.localIdentity(assignedReceiverIdentity(f.info, f.files, rhs))
		if !known || sameReceiverIdentity(identity, f.actual) || !provenDifferentReceiver(identity, f.actual) {
			return false
		}
	}
	return true
}

func assignmentPreservesReceiver(info *types.Info, assign *ast.AssignStmt, parameter flow.Key) bool {
	if len(assign.Lhs) != len(assign.Rhs) {
		return false
	}
	overlaps := 0
	for i, lhs := range assign.Lhs {
		written, ok := flow.KeyOf(info, lhs)
		if !ok || !overlappingKey(written, parameter) {
			if !nonOverlappingTargetSafe(info, lhs, parameter) {
				return false
			}
			continue
		}
		overlaps++
		rhs, ok := projectedAssignmentRHS(info, assign, i, written, parameter)
		if !ok {
			return false
		}
		read, ok := flow.KeyOf(info, rhs)
		if !ok || read != written {
			return false
		}
	}
	return overlaps == 1
}

func indirectAssignmentTarget(expr ast.Expr) bool {
	indirect := false
	ast.Inspect(expr, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.StarExpr, *ast.IndexExpr:
			indirect = true
		}
		return !indirect
	})
	return indirect
}

func nonOverlappingTargetSafe(info *types.Info, lhs ast.Expr, parameter flow.Key) bool {
	return !indirectAssignmentTarget(lhs) || indirectTargetProvenDisjoint(info, lhs, parameter)
}

func indirectTargetProvenDisjoint(info *types.Info, expr ast.Expr, parameter flow.Key) bool {
	index, ok := ast.Unparen(expr).(*ast.IndexExpr)
	if !ok || parameter.Path != "" || parameter.Root == nil {
		return false
	}
	targetType := info.TypeOf(index)
	parameterType := parameter.Root.Type()
	if targetType == nil || parameterType == nil || types.Identical(targetType, parameterType) {
		return false
	}
	base, ok := flow.KeyOf(info, index.X)
	return ok && base.Root != parameter.Root
}

func (f *receiverFlow) projectedIdentity(rhs ast.Expr, written flow.Key, value groupIdentity, known bool, site ast.Node) (groupIdentity, bool) {
	path, ok := receiverProjection(written, f.parameter)
	if !ok {
		return groupIdentity{}, false
	}
	if len(path) == 0 {
		return value, known
	}
	projected := compositePathValue(f.info, rhs, path)
	if projected == nil {
		return groupIdentity{}, false
	}
	return f.identity(projected, site)
}

func (f *receiverFlow) rememberAlias(lhs ast.Expr, assign *ast.AssignStmt, value groupIdentity, known bool) {
	obj := assignmentObject(f.info, lhs)
	if obj == nil {
		return
	}
	if known {
		f.env[obj] = aliasBinding{identity: value, at: assign}
		return
	}
	delete(f.env, obj)
}

func aliasWrites(info *types.Info, lit *ast.FuncLit) map[types.Object][]ast.Node {
	writes := make(map[types.Object][]ast.Node)
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		if _, nested := n.(*ast.FuncLit); nested {
			return false
		}
		recordAliasWrite(info, writes, n)
		return true
	})
	return writes
}

func recordAliasWrite(info *types.Info, writes map[types.Object][]ast.Node, n ast.Node) {
	switch n := n.(type) {
	case *ast.AssignStmt:
		recordAliasTargets(info, writes, n.Lhs, n)
	case *ast.RangeStmt:
		recordAliasTargets(info, writes, rangeTargets(n), n)
	}
}

func recordAliasTargets(info *types.Info, writes map[types.Object][]ast.Node, targets []ast.Expr, write ast.Node) {
	for _, lhs := range targets {
		if obj := assignmentObject(info, lhs); obj != nil {
			writes[obj] = append(writes[obj], write)
		}
	}
}

func assignmentObject(info *types.Info, expr ast.Expr) types.Object {
	id, ok := ast.Unparen(expr).(*ast.Ident)
	if !ok {
		return nil
	}
	if obj := info.Defs[id]; obj != nil {
		return obj
	}
	return info.Uses[id]
}

func (f *receiverFlow) unknownReceiver() {
	f.current = receiverValue{identity: groupIdentity{class: identityOpaque}}
}

func replacementReceiverValue(next groupIdentity, current receiverValue, actual groupIdentity) receiverValue {
	if sameReceiverIdentity(next, current.identity) {
		return receiverValue{identity: next, different: current.different}
	}
	if sameReceiverIdentity(next, actual) {
		return receiverValue{identity: next}
	}
	return receiverValue{identity: next, different: provenDifferentReceiver(next, actual)}
}

func sameReceiverIdentity(a, b groupIdentity) bool {
	if a.class == identityFresh || b.class == identityFresh {
		return a.class == identityFresh && b.class == identityFresh && a.alloc != nil && a.alloc == b.alloc
	}
	return a.key.Root != nil && a.key == b.key
}

func provenDifferentReceiver(replacement, current groupIdentity) bool {
	if replacement.class == identityDistinct {
		return true
	}
	if replacement.class == identityFresh {
		if replacement.local {
			return true
		}
		return !uncertainIdentity(current)
	}
	if parameterLocalDisjoint(replacement, current) {
		return true
	}
	if uncertainIdentity(replacement) || uncertainIdentity(current) {
		return false
	}
	return replacement.key.Root != nil && current.key.Root != nil && replacement.key != current.key
}

func parameterLocalDisjoint(a, b groupIdentity) bool {
	return a.class == identityParameter && localValueIdentity(b) || b.class == identityParameter && localValueIdentity(a)
}

func uncertainIdentity(identity groupIdentity) bool {
	return identity.class == identityOpaque || identity.class == identityParameter
}

func localValueIdentity(identity groupIdentity) bool {
	if identity.class != identityAddress || identity.key.Path != "" || identity.key.Root == nil {
		return false
	}
	obj, ok := identity.key.Root.(*types.Var)
	if !ok {
		return false
	}
	pkg := obj.Pkg()
	return pkg == nil || obj.Parent() != pkg.Scope()
}

func (f *receiverFlow) identity(expr ast.Expr, site ast.Node) (groupIdentity, bool) {
	if key, ok := flow.KeyOf(f.info, expr); ok && key == f.parameter {
		return f.current.identity, true
	}
	id, ok := ast.Unparen(expr).(*ast.Ident)
	if !ok {
		return f.localIdentity(assignedReceiverIdentity(f.info, f.files, expr))
	}
	if identity, ok := f.identIdentity(id, site); ok {
		return f.localIdentity(identity, true)
	}
	return f.localIdentity(assignedReceiverIdentity(f.info, f.files, expr))
}

func (f *receiverFlow) localIdentity(identity groupIdentity, known bool) (groupIdentity, bool) {
	if known && identity.class == identityFresh && identity.alloc != nil && f.lit.Pos() <= identity.alloc.Pos() && identity.alloc.End() <= f.lit.End() {
		identity.local = true
	}
	return identity, known
}

func (f *receiverFlow) identIdentity(id *ast.Ident, site ast.Node) (groupIdentity, bool) {
	obj := assignmentObject(f.info, id)
	if obj == nil {
		return groupIdentity{}, false
	}
	if binding, ok := f.env[obj]; ok {
		if f.aliasStable(obj, binding, site) {
			return binding.identity, true
		}
		if f.aliasProvenDistinct(obj, binding, site) {
			return groupIdentity{class: identityDistinct}, true
		}
		return groupIdentity{}, false
	}
	if !f.provenParameter(obj, f.actual.key.Root) {
		return groupIdentity{}, false
	}
	key, ok := flow.KeyOf(f.info, id)
	if !ok {
		return groupIdentity{}, false
	}
	return groupIdentity{key: key, class: identityParameter}, true
}

func (f *receiverFlow) aliasProvenDistinct(obj types.Object, binding aliasBinding, site ast.Node) bool {
	if sameReceiverIdentity(binding.identity, f.actual) || !provenDifferentReceiver(binding.identity, f.actual) {
		return false
	}
	for _, write := range f.writes[obj] {
		if !f.aliasWriteDistinct(write, obj, binding, site) {
			return false
		}
	}
	return true
}

func (f *receiverFlow) aliasWriteDistinct(write ast.Node, obj types.Object, binding aliasBinding, site ast.Node) bool {
	if write == binding.at {
		return true
	}
	crossesBinding := func(n ast.Node) bool {
		return f.graph.SameNode(n, binding.at)
	}
	if !f.graph.Reaches(write, site, crossesBinding) {
		return true
	}
	assign, ok := write.(*ast.AssignStmt)
	if !ok {
		return false
	}
	identity, ok := f.writtenAliasIdentity(assign, obj)
	return ok && !sameReceiverIdentity(identity, f.actual) && provenDifferentReceiver(identity, f.actual)
}

func (f *receiverFlow) writtenAliasIdentity(assign *ast.AssignStmt, obj types.Object) (groupIdentity, bool) {
	if len(assign.Lhs) != len(assign.Rhs) {
		return groupIdentity{}, false
	}
	for i, lhs := range assign.Lhs {
		if assignmentObject(f.info, lhs) == obj {
			return assignedReceiverIdentity(f.info, f.files, assign.Rhs[i])
		}
	}
	return groupIdentity{}, false
}

func (f *receiverFlow) aliasStable(obj types.Object, binding aliasBinding, site ast.Node) bool {
	for _, write := range f.writes[obj] {
		if write == binding.at {
			continue
		}
		crossesBinding := func(n ast.Node) bool {
			return f.graph.SameNode(n, binding.at)
		}
		if f.graph.Reaches(write, site, crossesBinding) {
			return false
		}
	}
	return true
}

func (f *receiverFlow) provenParameter(obj, local types.Object) bool {
	if !unchangedOuterParameter(f.info, f.files, f.lit, obj) || local == nil {
		return false
	}
	return sameDirectFunction(f.info, f.files, obj, local)
}

func unchangedOuterParameter(info *types.Info, files []*ast.File, lit *ast.FuncLit, obj types.Object) bool {
	return obj != nil && !callbackParameter(info, lit, obj) && provenUnchangedParameter(info, files, obj)
}

func sameDirectFunction(info *types.Info, files []*ast.File, a, b types.Object) bool {
	ownerA := directFunctionOwner(info, files, a)
	ownerB := directFunctionOwner(info, files, b)
	return ownerA != nil && ownerA == ownerB
}

func directFunctionOwner(info *types.Info, files []*ast.File, obj types.Object) ast.Node {
	var owner ast.Node
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			fnType, body := functionParts(n)
			if fnType == nil {
				return true
			}
			if parametersDeclare(info, fnType.Params, obj) || directBodyDeclares(info, body, obj) {
				owner = n
				return false
			}
			return true
		})
		if owner != nil {
			return owner
		}
	}
	return nil
}

func functionParts(n ast.Node) (*ast.FuncType, *ast.BlockStmt) {
	switch n := n.(type) {
	case *ast.FuncDecl:
		return n.Type, n.Body
	case *ast.FuncLit:
		return n.Type, n.Body
	}
	return nil, nil
}

func parametersDeclare(info *types.Info, params *ast.FieldList, obj types.Object) bool {
	if params == nil {
		return false
	}
	for _, field := range params.List {
		for _, name := range field.Names {
			if info.Defs[name] == obj {
				return true
			}
		}
	}
	return false
}

func directBodyDeclares(info *types.Info, body *ast.BlockStmt, obj types.Object) bool {
	if body == nil {
		return false
	}
	found := false
	ast.Inspect(body, func(inner ast.Node) bool {
		if found {
			return false
		}
		if _, nested := inner.(*ast.FuncLit); nested {
			return false
		}
		if id, ok := inner.(*ast.Ident); ok && info.Defs[id] == obj {
			found = true
			return false
		}
		return true
	})
	return found
}

func declaredParameter(info *types.Info, files []*ast.File, obj types.Object) bool {
	for _, file := range files {
		declared := false
		ast.Inspect(file, func(n ast.Node) bool {
			if declared {
				return false
			}
			fnType, _ := functionParts(n)
			if fnType != nil && parametersDeclare(info, fnType.Params, obj) {
				declared = true
				return false
			}
			return true
		})
		if declared {
			return true
		}
	}
	return false
}

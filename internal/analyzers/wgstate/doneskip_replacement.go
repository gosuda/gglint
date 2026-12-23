package wgstate

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"

	"github.com/gosuda/gglint/internal/flow"
)

type replacementCheck struct {
	pass  *analysis.Pass
	info  *types.Info
	files []*ast.File
	graph *flow.Graph
	site  ast.Node
	key   flow.Key
	add   *ast.CallExpr
}

func receiverReplacedBeforeSpawn(check replacementCheck, fn ast.Node) bool {
	replaced := false
	ast.Inspect(fn, func(n ast.Node) bool {
		if replaced {
			return false
		}
		if lit, nested := n.(*ast.FuncLit); nested && lit != fn {
			return false
		}
		assign, ok := n.(*ast.AssignStmt)
		if ok && assignmentReplacesBeforeSpawn(check, assign) {
			replaced = true
			return false
		}
		return true
	})
	return replaced
}

func assignmentReplacesBeforeSpawn(check replacementCheck, assign *ast.AssignStmt) bool {
	if expressionsContain(assign.Rhs, check.site) || !check.graph.Reaches(check.add, assign, nil) || !check.graph.Reaches(assign, check.site, nil) {
		return false
	}
	avoided := check.graph.Reaches(check.add, check.site, func(n ast.Node) bool { return check.graph.SameNode(n, assign) })
	if avoided {
		return false
	}
	for index, lhs := range assign.Lhs {
		written, ok := flow.KeyOf(check.info, lhs)
		if ok && overlappingKey(written, check.key) && assignmentProvesDifferentReceiver(check, assign, index, written) {
			return true
		}
	}
	return false
}

func assignmentProvesDifferentReceiver(check replacementCheck, assign *ast.AssignStmt, index int, written flow.Key) bool {
	rhs, ok := projectedAssignmentRHS(check.info, assign, index, written, check.key)
	if !ok {
		return false
	}
	replacement, ok := assignedReceiverIdentity(check.info, check.files, rhs)
	if !ok {
		return false
	}
	if replacement.class == identityFresh {
		return freshReplacementProven(check, replacement, assign) && freshReplacementAtSpawn(check, replacement, assign)
	}
	return nonFreshReplacementAtSpawn(check, rhs, replacement)
}

func nonFreshReplacementAtSpawn(check replacementCheck, rhs ast.Expr, replacement groupIdentity) bool {
	current, ok := currentReceiverIdentity(check)
	if !ok {
		return false
	}
	if replacement.class == identityOpaque && !parameterReplacesLocalValue(check, rhs, current) {
		return false
	}
	if replacement.class != identityOpaque && (current.class == identityOpaque || replacement.key == current.key) {
		return false
	}
	return receiverStillDifferentAtSpawn(check, current)
}

func parameterReplacesLocalValue(check replacementCheck, rhs ast.Expr, current groupIdentity) bool {
	obj := unchangedParameterObject(check.info, check.files, rhs)
	if obj == nil || !localValueIdentity(current) {
		return false
	}
	return sameDirectFunction(check.info, check.files, obj, current.key.Root)
}

func provenUnchangedParameter(info *types.Info, files []*ast.File, obj types.Object) bool {
	if obj == nil || !declaredParameter(info, files, obj) || objectReassigned(info, files, obj) {
		return false
	}
	owner := directFunctionOwner(info, files, obj)
	return owner != nil && !objectAddressTaken(info, owner, obj)
}

func unchangedParameterObject(info *types.Info, files []*ast.File, expr ast.Expr) types.Object {
	id, ok := ast.Unparen(expr).(*ast.Ident)
	if !ok {
		return nil
	}
	obj := info.Uses[id]
	if !provenUnchangedParameter(info, files, obj) {
		return nil
	}
	return obj
}

func freshReplacementProven(check replacementCheck, replacement groupIdentity, assign *ast.AssignStmt) bool {
	if replacement.key.Root == nil {
		return true
	}
	if replacement.alloc == nil {
		return false
	}
	return !check.graph.Reaches(check.add, assign, func(n ast.Node) bool {
		return check.graph.SameNode(n, replacement.alloc)
	})
}

func projectedAssignmentRHS(info *types.Info, assign *ast.AssignStmt, index int, written, receiver flow.Key) (ast.Expr, bool) {
	if index >= len(assign.Rhs) || len(assign.Lhs) != len(assign.Rhs) {
		return nil, false
	}
	path, ok := receiverProjection(written, receiver)
	if !ok {
		return nil, false
	}
	rhs := assign.Rhs[index]
	if len(path) != 0 {
		rhs = compositePathValue(info, rhs, path)
		if rhs == nil {
			return nil, false
		}
	}
	return rhs, true
}

func assignedReceiverIdentity(info *types.Info, files []*ast.File, rhs ast.Expr) (groupIdentity, bool) {
	switch x := ast.Unparen(rhs).(type) {
	case *ast.UnaryExpr:
		if x.Op != token.AND {
			return groupIdentity{}, false
		}
		if _, ok := ast.Unparen(x.X).(*ast.CompositeLit); ok {
			return groupIdentity{class: identityFresh, alloc: x}, true
		}
		key, ok := flow.KeyOf(info, x.X)
		if !ok {
			return groupIdentity{}, false
		}
		return groupIdentity{key: key, class: identityAddress}, true
	case *ast.Ident:
		return resolveIdentIdentity(info, files, x, 0)
	case *ast.CallExpr:
		if isNewCall(info, x) {
			return groupIdentity{class: identityFresh, alloc: x}, true
		}
	}
	return groupIdentity{}, false
}

func receiverProjection(written, receiver flow.Key) ([]string, bool) {
	if written.Root != receiver.Root {
		return nil, false
	}
	if written.Path == receiver.Path {
		return nil, true
	}
	prefix := written.Path + "."
	if !strings.HasPrefix(receiver.Path, prefix) {
		return nil, false
	}
	return strings.Split(strings.TrimPrefix(receiver.Path, prefix), "."), true
}

func currentReceiverIdentity(check replacementCheck) (groupIdentity, bool) {
	return receiverIdentityAt(check, check.add)
}

func freshReplacementAtSpawn(check replacementCheck, replacement groupIdentity, assign *ast.AssignStmt) bool {
	final, ok := receiverIdentityAt(check, check.site)
	if ok && sameReceiverIdentity(final, replacement) {
		return true
	}
	return laterWritesStayFresh(check, assign)
}

func laterWritesStayFresh(check replacementCheck, replacementWrite *ast.AssignStmt) bool {
	staysFresh := true
	for _, file := range check.files {
		ast.Inspect(file, func(n ast.Node) bool {
			if !staysFresh {
				return false
			}
			assign, ok := n.(*ast.AssignStmt)
			if !ok || assign == replacementWrite || !assignmentOverlapsKey(check.info, assign.Lhs, check.key) {
				return true
			}
			if !check.graph.Reaches(replacementWrite, assign, nil) || !check.graph.Reaches(assign, check.site, nil) {
				return true
			}
			staysFresh = assignmentWritesFresh(check, assign)
			return staysFresh
		})
	}
	return staysFresh
}

func assignmentWritesFresh(check replacementCheck, assign *ast.AssignStmt) bool {
	current, currentOK := currentReceiverIdentity(check)
	if !currentOK {
		return false
	}
	for index, lhs := range assign.Lhs {
		written, ok := flow.KeyOf(check.info, lhs)
		if !ok || !overlappingKey(written, check.key) {
			continue
		}
		if !assignmentWritesDistinctFresh(check, assign, index, written, current) {
			return false
		}
	}
	return true
}

func assignmentWritesDistinctFresh(check replacementCheck, assign *ast.AssignStmt, index int, written flow.Key, current groupIdentity) bool {
	rhs, ok := projectedAssignmentRHS(check.info, assign, index, written, check.key)
	if !ok {
		return false
	}
	identity, ok := assignedReceiverIdentity(check.info, check.files, rhs)
	if !ok || identity.class != identityFresh {
		return false
	}
	return !sameReceiverIdentity(identity, current) && provenDifferentReceiver(identity, current)
}

func receiverStillDifferentAtSpawn(check replacementCheck, current groupIdentity) bool {
	final, ok := receiverIdentityAt(check, check.site)
	if !ok || sameReceiverIdentity(final, current) {
		return false
	}
	return provenFinalDifferentReceiver(check, final, current)
}

func provenFinalDifferentReceiver(check replacementCheck, final, current groupIdentity) bool {
	if provenDifferentReceiver(final, current) {
		return true
	}
	if final.class != identityOpaque || !localValueIdentity(current) {
		return false
	}
	obj := final.key.Root
	if !provenUnchangedParameter(check.info, check.files, obj) {
		return false
	}
	return sameDirectFunction(check.info, check.files, obj, current.key.Root)
}

func receiverIdentityAt(check replacementCheck, site ast.Node) (groupIdentity, bool) {
	bound, uncertain := searchBindingKey(check.pass, check.info, check.files, check.graph, check.key, site)
	if uncertain {
		return groupIdentity{}, false
	}
	if bound != nil {
		return resolveBoundIdentity(check.info, check.files, check.key, bound, 0)
	}
	bound = definingValue(check.info, check.files, check.key.Root)
	if bound == nil {
		return groupIdentity{}, false
	}
	if check.key.Path != "" {
		bound = compositePathValue(check.info, bound, strings.Split(strings.TrimPrefix(check.key.Path, "."), "."))
		if bound == nil {
			return groupIdentity{}, false
		}
	}
	return resolveBoundIdentity(check.info, check.files, check.key, bound, 0)
}

func compositePathValue(info *types.Info, expr ast.Expr, path []string) ast.Expr {
	current := ast.Unparen(expr)
	for _, name := range path {
		if unary, ok := current.(*ast.UnaryExpr); ok && unary.Op == token.AND {
			current = ast.Unparen(unary.X)
		}
		lit, ok := current.(*ast.CompositeLit)
		if !ok {
			return nil
		}
		current = compositeFieldValue(info, lit, name)
		if current == nil {
			return nil
		}
	}
	return current
}

func compositeFieldValue(info *types.Info, lit *ast.CompositeLit, name string) ast.Expr {
	position := compositeFieldPosition(info.TypeOf(lit), name)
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

func compositeFieldPosition(t types.Type, name string) int {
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

func definedReceiverIdentity(info *types.Info, files []*ast.File, key flow.Key) (groupIdentity, bool) {
	bound := definingValue(info, files, key.Root)
	if receiverKeyUnstable(info, files, key) {
		return groupIdentity{}, false
	}
	if bound == nil {
		return zeroValueReceiverIdentity(key)
	}
	if key.Path != "" {
		bound = compositePathValue(info, bound, strings.Split(strings.TrimPrefix(key.Path, "."), "."))
		if bound == nil {
			return groupIdentity{}, false
		}
	}
	return resolveBoundIdentity(info, files, key, bound, 0)
}

func zeroValueReceiverIdentity(key flow.Key) (groupIdentity, bool) {
	if key.Path != "" || key.Root == nil {
		return groupIdentity{}, false
	}
	if _, pointer := types.Unalias(key.Root.Type()).Underlying().(*types.Pointer); pointer {
		return groupIdentity{}, false
	}
	return groupIdentity{key: key, class: identityAddress}, true
}

type receiverWriteState struct {
	rootWrites int
	fieldWrite bool
}

func (s *receiverWriteState) countWrites(info *types.Info, targets []ast.Expr, key flow.Key) {
	for _, target := range targets {
		if id, ok := ast.Unparen(target).(*ast.Ident); ok && (info.Uses[id] == key.Root || info.Defs[id] == key.Root) {
			s.rootWrites++
			continue
		}
		written, ok := flow.KeyOf(info, target)
		if ok && written.Root == key.Root && overlappingKey(written, key) {
			s.fieldWrite = true
		}
	}
}

func (s *receiverWriteState) observe(info *types.Info, n ast.Node, key flow.Key) {
	switch n := n.(type) {
	case *ast.AssignStmt:
		s.countWrites(info, n.Lhs, key)
	case *ast.RangeStmt:
		s.countWrites(info, rangeTargets(n), key)
	case *ast.ValueSpec:
		s.countSpec(info, n, key)
	}
}

func (s *receiverWriteState) countSpec(info *types.Info, spec *ast.ValueSpec, key flow.Key) {
	for _, id := range spec.Names {
		if info.Defs[id] == key.Root {
			s.rootWrites++
		}
	}
}

func receiverKeyUnstable(info *types.Info, files []*ast.File, key flow.Key) bool {
	state := new(receiverWriteState)
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			state.observe(info, n, key)
			return true
		})
	}
	return state.rootWrites != 1 || state.fieldWrite
}

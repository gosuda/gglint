package wgstate

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"github.com/gosuda/gglint/internal/flow"
)

type replacementCheck struct {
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
		if ok && overlappingKey(written, check.key) && assignmentProvesDifferentReceiver(check, assign, index) {
			return true
		}
	}
	return false
}

func assignmentProvesDifferentReceiver(check replacementCheck, assign *ast.AssignStmt, index int) bool {
	if index >= len(assign.Rhs) || len(assign.Lhs) != len(assign.Rhs) {
		return false
	}
	replacement, ok := assignedReceiverIdentity(check.info, check.files, assign.Rhs[index])
	if !ok {
		return false
	}
	if replacement.class == identityFresh {
		return true
	}
	current, ok := currentReceiverIdentity(check)
	if !ok || current.class == identityOpaque {
		return false
	}
	return replacement.key != current.key
}

func assignedReceiverIdentity(info *types.Info, files []*ast.File, rhs ast.Expr) (groupIdentity, bool) {
	switch x := ast.Unparen(rhs).(type) {
	case *ast.UnaryExpr:
		if x.Op != token.AND {
			return groupIdentity{}, false
		}
		if _, ok := ast.Unparen(x.X).(*ast.CompositeLit); ok {
			return groupIdentity{class: identityFresh}, true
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
			return groupIdentity{class: identityFresh}, true
		}
	}
	return groupIdentity{}, false
}

func currentReceiverIdentity(check replacementCheck) (groupIdentity, bool) {
	bound, uncertain := searchBinding(check.info, check.files, check.graph, check.key.Root, check.add)
	if uncertain {
		return groupIdentity{}, false
	}
	if bound == nil {
		bound = definingValue(check.info, check.files, check.key.Root)
	}
	if bound == nil {
		return groupIdentity{}, false
	}
	if check.key.Path != "" {
		bound = compositePathValue(bound, strings.Split(strings.TrimPrefix(check.key.Path, "."), "."))
		if bound == nil {
			return groupIdentity{}, false
		}
	}
	return resolveBoundIdentity(check.info, check.files, check.key, bound, 0)
}

func compositePathValue(expr ast.Expr, path []string) ast.Expr {
	current := ast.Unparen(expr)
	for _, name := range path {
		if unary, ok := current.(*ast.UnaryExpr); ok && unary.Op == token.AND {
			current = ast.Unparen(unary.X)
		}
		lit, ok := current.(*ast.CompositeLit)
		if !ok {
			return nil
		}
		current = compositeFieldValue(lit, name)
		if current == nil {
			return nil
		}
	}
	return current
}

func compositeFieldValue(lit *ast.CompositeLit, name string) ast.Expr {
	for _, element := range lit.Elts {
		kv, ok := element.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if id, ok := ast.Unparen(kv.Key).(*ast.Ident); ok && id.Name == name {
			return kv.Value
		}
	}
	return nil
}

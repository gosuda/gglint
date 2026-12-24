package flow

import (
	"go/ast"
	"go/types"
	"strings"
)

// Assigns reports a write to key or an enclosing field in this assignment.
// Sibling fields and shadowing declarations do not replace its receiver.
func Assigns(info *types.Info, n ast.Node, key Key) bool {
	switch n := n.(type) {
	case *ast.AssignStmt:
		for _, lhs := range n.Lhs {
			if replaces(info, lhs, key) {
				return true
			}
		}
	case *ast.RangeStmt:
		return replaces(info, n.Key, key) || replaces(info, n.Value, key)
	}
	return false
}

func replaces(info *types.Info, lhs ast.Expr, key Key) bool {
	k, ok := KeyOf(info, lhs)
	return ok && k.Root == key.Root && (k.Path == key.Path || strings.HasPrefix(key.Path, k.Path+"."))
}

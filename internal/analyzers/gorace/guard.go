package gorace

import (
	"go/ast"
	"go/types"

	"github.com/gosuda/gglint/internal/flow"
)

func sharedGuard(info *types.Info, body *ast.BlockStmt, keys []flow.Key) bool {
	for _, k := range keys {
		if !privateGuard(info, body, k) {
			return true
		}
	}
	return false
}

// Only discard a guard when each iteration creates separate storage. A
// pointer or channel declared in the loop may still alias a shared guard.
func privateGuard(info *types.Info, body *ast.BlockStmt, k flow.Key) bool {
	v, ok := k.Root.(*types.Var)
	if !ok || k.Path != "" || !bodyContains(body, v.Pos()) {
		return false
	}
	if _, pointer := v.Type().Underlying().(*types.Pointer); pointer {
		return false
	}
	if isMutexVar(v) {
		return true
	}
	if _, channel := v.Type().Underlying().(*types.Chan); !channel {
		return false
	}
	return freshChannel(info, body, k)
}

func freshChannel(info *types.Info, body *ast.BlockStmt, key flow.Key) bool {
	fresh, reassigned := false, false
	ast.Inspect(body, func(n ast.Node) bool {
		if reassigned {
			return false
		}
		if flow.Assigns(info, n, key) {
			reassigned = true
			return false
		}
		if size, ok := capOfMake(info, n, key); ok && size == 1 {
			fresh = true
		}
		return true
	})
	return fresh && !reassigned
}

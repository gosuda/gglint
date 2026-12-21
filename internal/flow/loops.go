package flow

import (
	"go/ast"
	"go/constant"
	"go/types"
)

// Loop pairs a loop with the body executed on each iteration.
type Loop struct {
	Stmt ast.Stmt
	Body *ast.BlockStmt
}

// Loops returns the loops of fn in outermost-first order, excluding nested functions.
func Loops(fn ast.Node) []Loop {
	var loops []Loop
	ast.Inspect(fn, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return n == fn
		case *ast.ForStmt:
			loops = append(loops, Loop{n, n.Body})
		case *ast.RangeStmt:
			loops = append(loops, Loop{n, n.Body})
		}
		return true
	})
	return loops
}

// RepeatedLoops returns the outermost and innermost loops that can execute
// site twice with the same root variable. Both are zero if none can repeat.
func RepeatedLoops(info *types.Info, loops []Loop, site ast.Node, root types.Object) (outer, inner Loop) {
	for _, loop := range loops {
		if !within(loop.Body, site) {
			continue
		}
		if n, ok := integerRange(info, loop.Stmt); ok {
			if n <= 0 {
				return Loop{}, Loop{}
			}
			if n == 1 {
				continue
			}
		}
		if root.Pos() >= loop.Stmt.Pos() && root.Pos() < loop.Stmt.End() {
			continue
		}
		if outer.Body == nil {
			outer = loop
		}
		inner = loop
	}
	return outer, inner
}

func integerRange(info *types.Info, stmt ast.Stmt) (int64, bool) {
	r, ok := stmt.(*ast.RangeStmt)
	if !ok {
		return 0, false
	}
	n := info.Types[r.X].Value
	if n == nil || n.Kind() != constant.Int {
		return 0, false
	}
	return constant.Int64Val(n)
}

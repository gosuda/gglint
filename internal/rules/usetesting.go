package rules

import (
	"go/ast"
	"go/types"
	"maps"

	"github.com/ldez/usetesting"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
	"golang.org/x/tools/go/types/typeutil"

	"github.com/gosuda/gglint/internal/config"
	"github.com/gosuda/gglint/internal/inspection"
)

func buildUsetesting(config.Config) []*analysis.Analyzer {
	return []*analysis.Analyzer{guardBodyless(usetesting.NewAnalyzer())}
}

func guardBodyless(upstream *analysis.Analyzer) *analysis.Analyzer {
	wrapped := *upstream
	run := upstream.Run
	wrapped.Run = func(pass *analysis.Pass) (any, error) {
		next := *pass
		if filtered, ok := withoutBodyless(pass.Files); ok {
			results := make(map[*analysis.Analyzer]any, len(pass.ResultOf)+1)
			maps.Copy(results, pass.ResultOf)
			results[inspect.Analyzer] = inspector.New(filtered)
			next.ResultOf = results
			next.Files = filtered
		}
		next.Report = func(d analysis.Diagnostic) {
			if len(d.SuggestedFixes) > 0 {
				d.SuggestedFixes = createTempFix(pass, d)
			}
			pass.Report(d)
		}
		return run(&next)
	}
	return &wrapped
}

// The upstream edit reprints the call and assumes the test parameter is
// still visible. Keep the original call and replace only its directory.
func createTempFix(pass *analysis.Pass, d analysis.Diagnostic) []analysis.SuggestedFix {
	if len(d.SuggestedFixes) != 1 || len(d.SuggestedFixes[0].TextEdits) != 1 {
		return nil
	}
	fix := d.SuggestedFixes[0]
	edit := fix.TextEdits[0]
	if edit.End <= edit.Pos {
		return nil
	}
	cur, found := inspection.Of(pass).Root().FindByPos(edit.Pos, edit.End)
	if !found {
		return nil
	}
	dir := createTempDir(pass.TypesInfo, cur.Node(), edit)
	if dir == nil {
		return nil
	}
	param := usableTestParam(pass, cur, dir)
	if param == nil {
		return nil
	}
	fix.TextEdits = []analysis.TextEdit{{Pos: dir.Pos(), End: dir.End(), NewText: []byte(param.Name() + ".TempDir()")}}
	return []analysis.SuggestedFix{fix}
}

func createTempDir(info *types.Info, node ast.Node, edit analysis.TextEdit) *ast.BasicLit {
	call, ok := node.(*ast.CallExpr)
	if !ok || len(call.Args) != 2 || call.Pos() != edit.Pos || call.End() != edit.End {
		return nil
	}
	callee := typeutil.StaticCallee(info, call)
	if callee == nil || callee.FullName() != "os.CreateTemp" {
		return nil
	}
	dir, ok := call.Args[0].(*ast.BasicLit)
	if !ok || dir.Value != `""` {
		return nil
	}
	return dir
}

// usableTestParam chooses the shortest safe cleanup lifetime. When the
// created file is discarded, the nearest visible test parameter is enough.
// Otherwise prefer the outermost visible test parameter, because a subtest
// cleanup can remove the file before the parent reads its saved path.
func usableTestParam(pass *analysis.Pass, cur inspector.Cursor, dir *ast.BasicLit) types.Object {
	candidates := testParamCandidates(pass.TypesInfo, cur)
	if len(candidates) == 0 {
		return nil
	}
	scope := pass.Pkg.Scope().Innermost(dir.Pos())
	if scope == nil {
		return nil
	}
	visible := make([]types.Object, 0, len(candidates))
	for _, param := range candidates {
		if _, found := scope.LookupParent(param.Name(), dir.Pos()); found == param {
			visible = append(visible, param)
		}
	}
	if len(visible) == 0 {
		return nil
	}
	if createTempFileDiscarded(cur) && !insideNestedFunction(pass.TypesInfo, cur) {
		return visible[0]
	}
	return visible[len(visible)-1]
}

// insideNestedFunction reports whether creation happens below a closure inside
// the nearest test callback. That closure can outlive a subtest and call its
// captured parameter after the subtest's cleanup can no longer run.
func insideNestedFunction(info *types.Info, cur inspector.Cursor) bool {
	for fn := range cur.Enclosing((*ast.FuncDecl)(nil), (*ast.FuncLit)(nil)) {
		field := firstParam(fn.Node())
		return field == nil || !isTestParamType(info.TypeOf(field.Type))
	}
	return false
}

func createTempFileDiscarded(cur inspector.Cursor) bool {
	assign, ok := cur.Parent().Node().(*ast.AssignStmt)
	if !ok || len(assign.Lhs) != 2 || len(assign.Rhs) != 1 {
		return false
	}
	ident, ok := ast.Unparen(assign.Lhs[0]).(*ast.Ident)
	return ok && ident.Name == "_"
}

func testParamCandidates(info *types.Info, cur inspector.Cursor) []types.Object {
	var params []types.Object
	for fn := range cur.Enclosing((*ast.FuncDecl)(nil), (*ast.FuncLit)(nil)) {
		field := firstParam(fn.Node())
		if field == nil || !isTestParamType(info.TypeOf(field.Type)) {
			continue
		}
		if len(field.Names) > 0 && field.Names[0].Name != "_" {
			params = append(params, info.Defs[field.Names[0]])
		}
	}
	return params
}

func firstParam(node ast.Node) *ast.Field {
	var ft *ast.FuncType
	switch fn := node.(type) {
	case *ast.FuncDecl:
		ft = fn.Type
	case *ast.FuncLit:
		ft = fn.Type
	default:
		return nil
	}
	if ft.Params.NumFields() == 0 {
		return nil
	}
	return ft.Params.List[0]
}

func isTestParamType(t types.Type) bool {
	t = types.Unalias(t)
	ptr, pointer := t.(*types.Pointer)
	if pointer {
		t = types.Unalias(ptr.Elem())
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != "testing" {
		return false
	}
	name := named.Obj().Name()
	if pointer {
		return name == "T" || name == "B"
	}
	return name == "TB"
}

func withoutBodyless(files []*ast.File) ([]*ast.File, bool) {
	filtered := make([]*ast.File, len(files))
	changed := false
	for i, file := range files {
		decls := make([]ast.Decl, 0, len(file.Decls))
		for _, d := range file.Decls {
			if fn, isFunc := d.(*ast.FuncDecl); isFunc && fn.Body == nil {
				continue
			}
			decls = append(decls, d)
		}
		if len(decls) == len(file.Decls) {
			filtered[i] = file
			continue
		}
		changed = true
		clone := *file
		clone.Decls = decls
		filtered[i] = &clone
	}
	if !changed {
		return nil, false
	}
	return filtered, true
}

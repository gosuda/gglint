package vettool

import (
	"go/ast"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis"

	"github.com/gosuda/gglint/internal/config"
	"github.com/gosuda/gglint/internal/rules"
)

func TestNolintStaysInItsEnclosingList(t *testing.T) {
	t.Parallel()
	const directive = "//nolint:printf // old call\n"
	const call = "fmt.Printf(\"%d\", \"x\")"
	const unused = "unused nolint directive for printf"
	for _, tc := range []struct {
		name   string
		source string
		want   []string
	}{
		{"function", "func A() {\n" + directive + "}\nfunc B() { " + call + " }", []string{"mismatch", unused}},
		{"inner block", "func A() { {\n" + directive + "}\n" + call + "\n}", []string{"mismatch", unused}},
		{"switch clause", "func A() { switch { case true:\n" + directive + "default:\n" + call + "\n} }", []string{"mismatch", unused}},
		{"select clause", "func A(ch chan int) { select { case <-ch:\n" + directive + "default:\n" + call + "\n} }", []string{"mismatch", unused}},
		{"switch body", "func A() { switch { case true:\n" + directive + call + "\n} }", nil},
		{"group end", "var ( X = 1\n" + directive + ")\nfunc B() { " + call + " }", []string{"mismatch", unused}},
		{"group member", "var (\n" + directive + "X, _ = " + call + "\n)", nil},
		{"field end", "type T struct { X int\n" + directive + "}\nfunc B() { " + call + " }", []string{"mismatch", unused}},
		{"field", "type T struct {\n" + directive + "Log func()\n}", nil},
		{"declaration", directive + "func B() {\n" + call + "\n}", nil},
		{"whole file", directive + "package p\nfunc A() {}\nfunc B() { " + call + " }", nil},
		{"trailing", "func B() {\n" + call + " " + directive + "}", nil},
		{"end of file", "var X = 1\n" + directive, []string{unused}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEngine(t, config.Config{Mode: config.Standard})
			src := tc.source
			if !strings.Contains(src, "package p") {
				src = "package p\n" + src
			}
			var got []string
			pass := newPass(t, "/work/p/a.go", src, func(d analysis.Diagnostic) { got = append(got, d.Message) })
			off := strings.Index(src, "fmt.Printf")
			if off < 0 {
				off = strings.Index(src, "Log")
			}
			if off >= 0 {
				pos := pass.Fset.File(pass.Files[0].FileStart).Pos(off)
				d := analysis.Diagnostic{Pos: pos, Message: "mismatch"}
				if e.keep(pass, rules.Rule{Name: "printf"}, "", d) {
					pass.Report(d)
				}
			}
			if _, err := e.nolintAnalyzer(nil).Run(pass); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("reported %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNolintScopesIgnoreLineDirectives(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "reused virtual line",
			src: "package p\n" +
				"//line first.go:2\n" +
				"var Suppressed = 1 //nolint:probe // intentional\n" +
				"//line second.go:2\n" +
				"var Reported = 2\n",
		},
		{
			name: "standalone directive under remapping",
			src: "package p\n" +
				"//line virtual.go:2\n" +
				"//nolint:probe // intentional\n" +
				"var Suppressed = 1\n" +
				"var Reported = 2\n",
		},
		{
			name: "virtual line beyond physical file",
			src: "package p\n" +
				"//line virtual.go:1000\n" +
				"var Suppressed = 1 //nolint:probe // intentional\n" +
				"var Reported = 2\n",
		},
		{
			name: "declaration spans a line reset",
			src: "package p\n" +
				"//nolint:probe // intentional\n" +
				"//line virtual.go:1000\n" +
				"var (\n\tSuppressed = 1\n" +
				"//line virtual.go:1\n" +
				"\tAlsoSuppressed = 2\n)\n" +
				"var Reported = 3\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEngine(t, config.Config{Mode: config.Standard, Tests: true})
			e.known["probe"], e.selected["probe"] = true, true
			var got []string
			pass := newPass(t, "/work/p/a.go", tc.src, func(d analysis.Diagnostic) { got = append(got, d.Message) })
			probe := &analysis.Analyzer{
				Name: "probe",
				Doc:  "reports variable declarations",
				Run: func(pass *analysis.Pass) (any, error) {
					ast.Inspect(pass.Files[0], func(node ast.Node) bool {
						if value, ok := node.(*ast.ValueSpec); ok {
							pass.Reportf(value.Pos(), "probe %s", value.Names[0].Name)
						}
						return true
					})
					return nil, nil
				},
			}
			rule := rules.Rule{Name: "probe", Build: func(config.Config) []*analysis.Analyzer { return []*analysis.Analyzer{probe} }}
			for _, analyzer := range reportPanics(e.analyzers([]rules.Rule{rule}, false)) {
				if _, err := analyzer.Run(pass); err != nil {
					t.Fatalf("run %s: %v", analyzer.Name, err)
				}
			}
			if _, err := e.nolintAnalyzer(nil).Run(pass); err != nil {
				t.Fatalf("run nolint: %v", err)
			}
			if want := []string{"probe Reported"}; !slices.Equal(got, want) {
				t.Fatalf("reported %q, want %q", got, want)
			}
		})
	}
}

func TestNolintBetweenLabelAndStatementTargetsThatStatement(t *testing.T) {
	t.Parallel()
	e := newTestEngine(t, config.Config{Mode: config.Standard})
	e.known["probe"], e.selected["probe"] = true, true
	src := "package p\n" +
		"func A() {\n" +
		"retry:\n" +
		"//nolint:probe // legacy\n" +
		"print(\"legacy\")\n" +
		"print(\"new\")\n" +
		"}\n"
	var got []string
	pass := newPass(t, "/work/p/a.go", src, func(d analysis.Diagnostic) { got = append(got, d.Message) })
	for _, message := range []string{"legacy", "new"} {
		off := strings.Index(src, "print(\""+message+"\")")
		pos := pass.Fset.File(pass.Files[0].FileStart).Pos(off)
		d := analysis.Diagnostic{Pos: pos, Message: message}
		if e.keep(pass, rules.Rule{Name: "probe"}, "", d) {
			pass.Report(d)
		}
	}
	if _, err := e.nolintAnalyzer(nil).Run(pass); err != nil {
		t.Fatalf("run nolint: %v", err)
	}
	if want := []string{"new"}; !slices.Equal(got, want) {
		t.Fatalf("reported %q, want %q", got, want)
	}
}

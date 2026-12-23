package rules_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/checker"
	"golang.org/x/tools/go/packages"

	"github.com/gosuda/gglint/internal/analyzertest"
	"github.com/gosuda/gglint/internal/config"
	"github.com/gosuda/gglint/internal/rules"
)

const usetestingStubSrc = "package p\n\nimport (\n\t_ \"unsafe\"\n\t\"os\"\n\t\"testing\"\n)\n\n//go:linkname stub p.impl\nfunc stub(t *testing.T)\n\nfunc TestMkdir(t *testing.T) {\n\t_, _ = os.CreateTemp(\"\", \"\")\n}\n"

func writeUsetestingSrc(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/p\n\ngo 1.27\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "p.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func analyzeUsetestingSrc(t *testing.T, src string) []analysis.Diagnostic {
	t.Helper()
	pkg := loadUsetestingPackage(t, writeUsetestingSrc(t, src))
	return analyzeUsetestingPkg(t, pkg)
}

func analyzeUsetestingPkg(t *testing.T, pkg *packages.Package) []analysis.Diagnostic {
	t.Helper()
	graph, err := checker.Analyze([]*analysis.Analyzer{buildUsetestingAnalyzer(t)}, analyzertest.RootOnlyPackages([]*packages.Package{pkg}), nil)
	if err != nil {
		t.Fatalf("analyze: %v", err)
	}
	var diags []analysis.Diagnostic
	for _, root := range graph.Roots {
		if root.Err != nil {
			t.Fatalf("analyzer %s: %v", root.Analyzer.Name, root.Err)
		}
		diags = append(diags, root.Diagnostics...)
	}
	return diags
}

func diagnosticHasFix(d analysis.Diagnostic) bool {
	for _, fix := range d.SuggestedFixes {
		if len(fix.TextEdits) > 0 {
			return true
		}
	}
	return false
}

func loadUsetestingPackage(t *testing.T, dir string) *packages.Package {
	t.Helper()
	cfg := &packages.Config{
		Context: t.Context(),
		Dir:     dir,
		Mode:    packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedImports | packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesInfo | packages.NeedTypesSizes | packages.NeedModule,
		Env:     append(os.Environ(), "GO111MODULE=on", "GOFLAGS=-mod=mod", "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local"),
	}
	pkgs, err := packages.Load(cfg, ".")
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) != 1 || len(pkgs[0].Errors) > 0 {
		t.Fatalf("load: got %v", pkgs)
	}
	return pkgs[0]
}

func buildUsetestingAnalyzer(t *testing.T) *analysis.Analyzer {
	t.Helper()
	selected, err := rules.Select(config.Config{Mode: config.Standard})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range selected {
		if r.Name != "usetesting" {
			continue
		}
		built := r.Build(config.Config{Mode: config.Standard})
		if len(built) != 1 {
			t.Fatalf("usetesting builds %d analyzers; want 1", len(built))
		}
		return built[0]
	}
	t.Fatal("usetesting is not selected")
	return nil
}

func TestUsetestingSkipsBodylessFuncDecl(t *testing.T) {
	t.Parallel()
	for _, d := range analyzeUsetestingSrc(t, usetestingStubSrc) {
		if !strings.Contains(d.Message, "CreateTemp") {
			continue
		}
		if !diagnosticHasFix(d) {
			t.Fatal("CreateTemp finding carries no fix")
		}
		return
	}
	t.Fatal("want one CreateTemp finding with a fix, got none")
}

func TestUsetestingDropsFixForUnnamedParam(t *testing.T) {
	t.Parallel()
	src := "package p\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc helper(testing.TB) {\n\tf, _ := os.CreateTemp(\"\", \"x\")\n\t_ = f\n}\n\nfunc helperBlank(_ testing.TB) {\n\tf, _ := os.CreateTemp(\"\", \"x\")\n\t_ = f\n}\n"
	seen := 0
	for _, d := range analyzeUsetestingSrc(t, src) {
		if !strings.Contains(d.Message, "CreateTemp") {
			continue
		}
		seen++
		if diagnosticHasFix(d) {
			t.Fatalf("diagnostic for unnamed testing parameter carries a fix: %v", d.Message)
		}
	}
	if seen != 2 {
		t.Fatalf("want 2 CreateTemp findings without fixes, got %d", seen)
	}
}

func TestUsetestingKeepsFixForNestedLiteralInNamedTest(t *testing.T) {
	t.Parallel()
	src := "package p\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestNested(t *testing.T) {\n\tf := func(testing.TB) {\n\t\t_, _ = os.CreateTemp(\"\", \"x\")\n\t}\n\t_ = f\n}\n"
	for _, d := range analyzeUsetestingSrc(t, src) {
		if !strings.Contains(d.Message, "CreateTemp") {
			continue
		}
		if !diagnosticHasFix(d) {
			t.Fatal("nested literal finding in named test carries no fix")
		}
		return
	}
	t.Fatal("want one CreateTemp finding with a fix, got none")
}

func TestUsetestingChecksBindingsAndPreservesArguments(t *testing.T) {
	t.Parallel()
	const src = `package p

import (
	"os"
	"testing"
)

type fake struct{}
func (fake) CreateTemp(string, string) (int, int) { return 0, 0 }
func pattern() string { return "x" }

func TestTemp(t *testing.T) {
	if t := 1; t > 0 {
		_, _ = os.CreateTemp("", "x")
	}
	{
		os := fake{}
		_, _ = os.CreateTemp("", "x")
	}
	_, _ = os.CreateTemp(/* dir */ "", /* keep */ pattern())
}
`
	pkg := loadUsetestingPackage(t, writeUsetestingSrc(t, src))
	var edits []analysis.TextEdit
	for _, d := range analyzeUsetestingPkg(t, pkg) {
		for _, fix := range d.SuggestedFixes {
			edits = append(edits, fix.TextEdits...)
		}
	}
	if len(edits) != 1 {
		t.Fatalf("got %d edits, want only the unshadowed call", len(edits))
	}
	edit := edits[0]
	tf := pkg.Fset.File(edit.Pos)
	got := src[:tf.Offset(edit.Pos)] + string(edit.NewText) + src[tf.Offset(edit.End):]
	want := strings.Replace(src, `/* dir */ ""`, "/* dir */ t.TempDir()", 1)
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	for _, d := range analyzeUsetestingSrc(t, got) {
		if diagnosticHasFix(d) {
			t.Fatalf("unexpected fix after rewriting: %s", d.Message)
		}
	}
}

func TestUsetestingUsesDirectSubtestBelowAliasedParent(t *testing.T) {
	t.Parallel()
	const src = `package p

import (
	"os"
	"testing"
)

type testT = testing.T

func TestFiles(parent *testT) {
	parent.Run("child", func(child *testing.T) {
		_, _ = os.CreateTemp("", "fixture")
	})
}
`
	var edits []analysis.TextEdit
	for _, d := range analyzeUsetestingSrc(t, src) {
		for _, fix := range d.SuggestedFixes {
			edits = append(edits, fix.TextEdits...)
		}
	}
	if len(edits) != 1 || string(edits[0].NewText) != "child.TempDir()" {
		t.Fatalf("edits %v, want one child.TempDir replacement", edits)
	}
}

func TestUsetestingUsesParentForDeferredClosure(t *testing.T) {
	t.Parallel()
	const src = `package p

import (
	"os"
	"testing"
)

func TestReport(parent *testing.T) {
	var later func()
	parent.Run("setup", func(child *testing.T) {
		later = func() {
			_, _ = os.CreateTemp("", "report")
		}
	})
	parent.Run("use", func(child *testing.T) {
		later()
	})
}
`
	var texts []string
	for _, d := range analyzeUsetestingSrc(t, src) {
		for _, fix := range d.SuggestedFixes {
			for _, edit := range fix.TextEdits {
				texts = append(texts, string(edit.NewText))
			}
		}
	}
	if len(texts) != 1 || texts[0] != "parent.TempDir()" {
		t.Fatalf("edits %v, want one parent.TempDir replacement", texts)
	}
}

func TestUsetestingKeepsFixForDirectSubtest(t *testing.T) {
	t.Parallel()
	src := "package p\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestOuter(t *testing.T) {\n\tt.Run(\"x\", func(t *testing.T) {\n\t\t_, _ = os.CreateTemp(\"\", \"x\")\n\t})\n}\n"
	for _, d := range analyzeUsetestingSrc(t, src) {
		if !strings.Contains(d.Message, "CreateTemp") {
			continue
		}
		if !diagnosticHasFix(d) {
			t.Fatal("direct subtest finding carries no fix")
		}
		return
	}
	t.Fatal("want one direct-subtest CreateTemp finding, got none")
}

func TestUsetestingAppliedParentFixReadsFileAfterSubtest(t *testing.T) {
	t.Parallel()
	const src = `package p

import (
	"os"
	"testing"
)

func TestReport(parent *testing.T) {
	var name string
	parent.Run("generate", func(child *testing.T) {
		f, err := os.CreateTemp("", "report")
		if err != nil {
			child.Fatal(err)
		}
		name = f.Name()
		if err := f.Close(); err != nil {
			child.Fatal(err)
		}
	})
	data, err := os.ReadFile(name)
	if err != nil {
		parent.Fatal(err)
	}
	_ = data
}
`
	dir := writeUsetestingSrc(t, src)
	pkg := loadUsetestingPackage(t, dir)
	var edits []analysis.TextEdit
	for _, d := range analyzeUsetestingPkg(t, pkg) {
		for _, fix := range d.SuggestedFixes {
			edits = append(edits, fix.TextEdits...)
		}
	}
	if len(edits) != 1 {
		t.Fatalf("got %d edits, want one", len(edits))
	}
	edit := edits[0]
	tf := pkg.Fset.File(edit.Pos)
	fixed := src[:tf.Offset(edit.Pos)] + string(edit.NewText) + src[tf.Offset(edit.End):]
	if !strings.Contains(fixed, "parent.TempDir()") {
		t.Fatalf("fixed source does not use the parent cleanup owner: %s", fixed)
	}
	if err := os.WriteFile(filepath.Join(dir, "p.go"), []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "p_test.go"), []byte(fixed), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GO111MODULE=on", "GOFLAGS=-mod=mod", "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go test after applying the fix: %v\n%s", err, out)
	}
}

func TestUsetestingUsesParentWhenPathOutlivesSubtest(t *testing.T) {
	t.Parallel()
	const src = `package p

import (
	"os"
	"testing"
)

func TestReport(parent *testing.T) {
	var name string
	parent.Run("generate", func(child *testing.T) {
		f, _ := os.CreateTemp("", "report")
		name = f.Name()
		_ = f.Close()
	})
	_, _ = os.ReadFile(name)
}
`
	var texts []string
	for _, d := range analyzeUsetestingSrc(t, src) {
		for _, fix := range d.SuggestedFixes {
			for _, edit := range fix.TextEdits {
				texts = append(texts, string(edit.NewText))
			}
		}
	}
	if len(texts) != 1 || texts[0] != "parent.TempDir()" {
		t.Fatalf("edits %v, want one parent.TempDir replacement", texts)
	}
}

func TestUsetestingSearchesOutwardWhenSubtestParamIsShadowed(t *testing.T) {
	t.Parallel()
	const src = `package p

import (
	"os"
	"testing"
)

type node struct{ Name string }

func TestTree(parent *testing.T) {
	nodes := []node{{Name: "x"}}
	parent.Run("child", func(child *testing.T) {
		for _, child := range nodes {
			_, _ = os.CreateTemp("", child.Name)
		}
	})
}
`
	var texts []string
	for _, d := range analyzeUsetestingSrc(t, src) {
		for _, fix := range d.SuggestedFixes {
			for _, edit := range fix.TextEdits {
				texts = append(texts, string(edit.NewText))
			}
		}
	}
	if len(texts) != 1 || texts[0] != "parent.TempDir()" {
		t.Fatalf("edits %v, want one parent.TempDir replacement", texts)
	}
}

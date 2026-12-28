package cli_test

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func siblingWorkspace(t *testing.T) string {
	t.Helper()
	dir := gitWorkspace(t, map[string]string{"x/x.go": brokenSource})
	aPath := filepath.Join(dir, "a", "a.go")
	writeFile(t, aPath, readFile(t, aPath)+"\nfunc Worse() {\n\tlogf(\"%d\\n\", \"z\")\n}\n")
	bPath := filepath.Join(dir, "b", "b.go")
	b := readFile(t, bPath)
	changed := strings.Replace(b, `"%s\n", "x"`, `"%d\n", "x"`, 1)
	if changed == b {
		t.Fatal("fixture b/b.go printf call not found")
	}
	writeFile(t, bPath, changed)
	writeFile(t, filepath.Join(dir, "b", "extra.go"), "package b\n\nimport \"fmt\"\n\nfunc ExtraBad() {\n\tfmt.Printf(\"%d\\n\", \"u\")\n}\n")
	cPath := filepath.Join(dir, "c", "c.go")
	writeFile(t, cPath, readFile(t, cPath)+"\nfunc Worse() {\n\tlogf(\"%d\\n\", \"c2\")\n}\n")
	return dir
}

func atPrinted(t *testing.T, dir, token, printed, lookup, needle string) string {
	t.Helper()
	line, _ := position(t, dir, lookup, needle)
	return token + " " + printed + ":" + strconv.Itoa(line)
}

func TestNewFromRevSiblingSelectionFromChildKeepsChangedAndUntracked(t *testing.T) {
	t.Parallel()
	dir := siblingWorkspace(t)
	sub := filepath.Join(dir, "a")
	doc, _ := lintJSONStderr(t, sub, "gglint: config ../gglint.toml\n", "-new-from-rev", "HEAD", ".", "../b")
	want := []string{
		atPrinted(t, dir, "printf", "a.go", "a/a.go", printfVerb("z")),
		atPrinted(t, dir, "printf", "../b/b.go", "b/b.go", printfVerb("x")),
		atPrinted(t, dir, "printf", "../b/extra.go", "b/extra.go", printfVerb("u")),
	}
	slices.Sort(want)
	if got := located(doc, func(jsonFinding) bool { return true }); !slices.Equal(got, want) {
		t.Errorf("findings %v, want %v", got, want)
	}
}

func TestNewFromRevSiblingSelectionFromRootKeepsChangedAndUntracked(t *testing.T) {
	t.Parallel()
	dir := siblingWorkspace(t)
	doc, _ := lintJSONStderr(t, dir, configFileLine, "-new-from-rev", "HEAD", "./a", "./b")
	want := []string{
		at(t, dir, "printf", "a/a.go", printfVerb("z")),
		at(t, dir, "printf", "b/b.go", printfVerb("x")),
		at(t, dir, "printf", "b/extra.go", printfVerb("u")),
	}
	slices.Sort(want)
	if got := located(doc, func(jsonFinding) bool { return true }); !slices.Equal(got, want) {
		t.Errorf("findings %v, want %v", got, want)
	}
}

func TestNewFromRevSiblingSelectionKeepsTypecheck(t *testing.T) {
	t.Parallel()
	dir := siblingWorkspace(t)
	sub := filepath.Join(dir, "a")
	doc, _ := lintJSONStderr(t, sub, "gglint: config ../gglint.toml\n", "-new-from-rev", "HEAD", ".", "../b", "../x")
	want := []string{
		atPrinted(t, dir, "printf", "a.go", "a/a.go", printfVerb("z")),
		atPrinted(t, dir, "printf", "../b/b.go", "b/b.go", printfVerb("x")),
		atPrinted(t, dir, "printf", "../b/extra.go", "b/extra.go", printfVerb("u")),
		atPrinted(t, dir, "typecheck", "../x/x.go", "x/x.go", "return"),
	}
	slices.Sort(want)
	if got := located(doc, func(jsonFinding) bool { return true }); !slices.Equal(got, want) {
		t.Errorf("findings %v, want %v", got, want)
	}
}

func TestNewFromRevSiblingSelectionExcludesUnselectedChangedPackages(t *testing.T) {
	t.Parallel()
	dir := siblingWorkspace(t)
	sub := filepath.Join(dir, "a")
	doc, _ := lintJSONStderr(t, sub, "gglint: config ../gglint.toml\n", "-new-from-rev", "HEAD", ".")
	want := []string{atPrinted(t, dir, "printf", "a.go", "a/a.go", printfVerb("z"))}
	if got := located(doc, func(jsonFinding) bool { return true }); !slices.Equal(got, want) {
		t.Errorf("findings %v, want %v", got, want)
	}
}

func TestNewFromRevPackageEndingInGo(t *testing.T) {
	t.Parallel()
	const file = "checks.go/checks.go"
	dir := gitWorkspace(t, map[string]string{file: "package checks\n"})
	writeFile(t, filepath.Join(dir, file), "package checks\n\nimport \"fmt\"\n\nfunc Bad() { fmt.Printf(\"%d\", \"not an integer\") }\n")
	for _, pattern := range []string{"example.com/modes/checks.go", "./checks.go", "./checks.go/checks.go"} {
		doc, _ := lintJSONStderr(t, dir, configFileLine, "-new-from-rev", "HEAD", pattern)
		got := located(doc, func(jsonFinding) bool { return true })
		want := []string{at(t, dir, "printf", file, "fmt.Printf")}
		if !slices.Equal(got, want) {
			t.Errorf("findings for %s = %v, want %v", pattern, got, want)
		}
	}
}

func TestNewFromRevExplicitExternalFileIsDiffError(t *testing.T) {
	t.Parallel()
	dir := gitWorkspace(t, nil)
	const outsideSource = "package outside\n\nimport \"fmt\"\n\nfunc Bad() {\n\tfmt.Printf(\"%d\\n\", \"x\")\n}\n"
	absFile := filepath.Join(t.TempDir(), "outside.go")
	writeFile(t, absFile, outsideSource)
	relPattern, err := filepath.Rel(dir, absFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, pattern := range []string{absFile, filepath.ToSlash(relPattern)} {
		checkExternalDiff(t, dir, pattern, "-new-from-rev", "HEAD")
		checkExternalDiff(t, dir, pattern, "-fix", "-new-from-rev", "HEAD")
	}
	if readFile(t, absFile) != outsideSource {
		t.Error("rejected selection changed the external source")
	}
}

func checkExternalDiff(t *testing.T, dir, pattern string, flags ...string) {
	t.Helper()
	args := append([]string{"run"}, flags...)
	got := gglint(t, dir, append(args, pattern)...)
	if got.code != 3 || got.stdout != "" || !strings.HasPrefix(got.stderr, configFileLine+"gglint: diff: ") || !strings.Contains(got.stderr, "outside the work tree") || !strings.Contains(got.stderr, "outside.go") {
		t.Errorf("pattern %q: exit %d, stdout %q, stderr %q; want exit 3, empty stdout, gglint: diff: outside the work tree error", pattern, got.code, got.stdout, got.stderr)
	}
}

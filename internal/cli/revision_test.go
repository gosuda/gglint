package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/gglint/internal/config"
)

func TestFixPreflightsRevision(t *testing.T) {
	t.Parallel()
	for _, rev := range []string{"-bad", "no-such-rev", "HEAD"} {
		var dir string
		if rev == "HEAD" {
			dir = workspace(t, "")
		} else {
			dir = gitWorkspace(t, nil)
		}
		path := filepath.Join(dir, "i", "i.go")
		before := readFile(t, path)
		got := gglint(t, dir, "run", "-fix", "-new-from-rev="+rev, "./i")
		prefix := "gglint: diff: "
		if rev != "HEAD" {
			prefix = configFileLine + prefix
		}
		if got.code != 3 || got.stdout != "" || !strings.HasPrefix(got.stderr, prefix) || readFile(t, path) != before {
			t.Errorf("revision %q: %+v, expected diff error and untouched source", rev, got)
		}
	}
}

func TestFixFiltersAgainstEditedLines(t *testing.T) {
	t.Parallel()
	dir := gitWorkspace(t, nil)
	file := filepath.Join(dir, "a", "a.go")
	writeFile(t, file, readFile(t, file)+"\n\n\n\nfunc Worse(){\nlogf(\"%d\\n\",\"z\")\n}\n")
	doc, _ := lintJSONStderr(t, dir, configFileLine, "-fix", "-new-from-rev", "HEAD", "./a")
	line, _ := position(t, dir, "a/a.go", printfVerb("z"))
	if _, ok := findAt(doc, "printf", "a/a.go", line); !ok {
		t.Fatalf("missing post-fix diagnostic on line %d: %+v", line, doc)
	}
}

func TestNewFromRevUsesPhysicalLinesForRemappedDiagnostics(t *testing.T) {
	t.Parallel()
	dir := gitWorkspace(t, nil)
	file := filepath.Join(dir, "a", "a.go")
	writeFile(t, file, readFile(t, file)+"\nfunc Worse() {\n//line /outside/virtual.go:100\n\tlogf(\"%d\\n\", \"z\")\n}\n")
	doc, stdout := lintJSONStderr(t, dir, configFileLine, "-new-from-rev", "HEAD", "./a")
	if len(doc.Findings) != 1 || doc.Findings[0].Rule != "printf" || !strings.HasSuffix(doc.Findings[0].Path, "virtual.go") || doc.Findings[0].Line != 100 || strings.Contains(stdout, "gglint-internal-physical-position") {
		t.Fatalf("findings %+v, want only the remapped printf diagnostic at virtual.go:100 without internal related positions", doc.Findings)
	}
}

func TestFixRangeFiltersAgainstEditedLines(t *testing.T) {
	t.Parallel()
	dir := gitWorkspace(t, nil)
	file := filepath.Join(dir, "a", "a.go")
	original := readFile(t, file)
	base := strings.Replace(original, "\nfunc Bad() {\n\tlogf(\"%d\\n\", \"x\")\n}\n", "", 1)
	if base == original {
		t.Fatal("fixture printf call not found")
	}
	writeFile(t, file, base)
	git(t, dir, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qam", "remove printf")
	head := base + "\n\nfunc Bad() {\n\tlogf(\"%d\\n\", \"x\")\n}\n"
	writeFile(t, file, head)
	git(t, dir, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qam", "add printf")
	doc, _ := lintJSONStderr(t, dir, configFileLine, "-fix", "-new-from-rev", "HEAD~1..HEAD", "./a")
	if readFile(t, file) == head {
		t.Fatal("the fixture did not exercise a post-fix line shift")
	}
	line, _ := position(t, dir, "a/a.go", printfVerb("x"))
	if _, ok := findAt(doc, "printf", "a/a.go", line); !ok {
		t.Fatalf("missing post-fix range diagnostic on line %d: %+v", line, doc)
	}
}

func TestFixAppliesGofumptOutsideGitTree(t *testing.T) {
	t.Parallel()
	toml := onlyRulesConfig(t, config.Standard, "gofumpt")
	dir := workspace(t, toml)
	if err := os.Remove(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	assertResult(t, gglint(t, dir, "run", "-fix", "./i"), result{stdout: agentSummary(0, 0, ""), stderr: configLine(toml)})
	if got, want := readFile(t, filepath.Join(dir, "i", "i.go")), "package i\n\nfunc One() int {\n\treturn 1\n}\n"; got != want {
		t.Fatalf("i.go = %q, want %q", got, want)
	}
}

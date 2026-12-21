package cli_test

import (
	"path/filepath"
	"strings"
	"testing"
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
		if got.code != 3 || got.stdout != "" || !strings.HasPrefix(got.stderr, "gglint: diff: ") || readFile(t, path) != before {
			t.Errorf("revision %q: %+v, expected diff error and untouched source", rev, got)
		}
	}
}

func TestFixFiltersAgainstEditedLines(t *testing.T) {
	t.Parallel()
	dir := gitWorkspace(t, nil)
	file := filepath.Join(dir, "a", "a.go")
	writeFile(t, file, readFile(t, file)+"\n\n\n\nfunc Worse(){\nlogf(\"%d\\n\",\"z\")\n}\n")
	doc, _ := lintJSON(t, dir, "-fix", "-new-from-rev", "HEAD", "./a")
	line, _ := position(t, dir, "a/a.go", printfVerb("z"))
	if _, ok := findAt(doc, "printf", "a/a.go", line); !ok {
		t.Fatalf("missing post-fix diagnostic on line %d: %+v", line, doc)
	}
}

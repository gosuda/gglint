package misspell_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis"

	"github.com/gosuda/gglint/internal/analyzers/misspell"
)

func TestProseOnly(t *testing.T) {
	t.Parallel()
	const sample = `//go:build TOKEN
// +build TOKEN

package p

/*
void TOKEN(void);
*/
import "C"

import (
	// TOKEN
	"C"
)

//go:embed TOKEN
var asset string

//go:generate echo TOKEN
// receive
const WireKey = "TOKEN" // receive

var TOKEN = ` + "`TOKEN`" + ` /* café receive` + "\n" + `receive */
`
	const typo = "rec" + "ieve"
	want := strings.ReplaceAll(sample, "TOKEN", typo)
	src := strings.ReplaceAll(want, "receive", typo)
	for _, eol := range []string{"\n", "\r\n"} {
		before := strings.ReplaceAll(src, "\n", eol)
		after := strings.ReplaceAll(want, "\n", eol)
		got := fixComments(t, before)
		if got != after {
			t.Fatalf("got %q, want %q", got, after)
		}
		if fixComments(t, got) != got {
			t.Fatal("second spelling pass changed the file")
		}
	}
}

func fixComments(t *testing.T, src string) string {
	t.Helper()
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "p.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var edits []analysis.TextEdit
	pass := &analysis.Pass{
		Fset:     fs,
		Files:    []*ast.File{f},
		ReadFile: func(string) ([]byte, error) { return []byte(src), nil },
		Report: func(d analysis.Diagnostic) {
			edits = append(edits, d.SuggestedFixes[0].TextEdits...)
		},
	}
	if _, err := misspell.Analyzer.Run(pass); err != nil {
		t.Fatal(err)
	}
	tf := fs.File(f.FileStart)
	for _, edit := range slices.Backward(edits) {
		src = src[:tf.Offset(edit.Pos)] + string(edit.NewText) + src[tf.Offset(edit.End):]
	}
	return src
}

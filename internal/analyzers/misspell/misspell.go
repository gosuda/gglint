package misspell

import (
	"fmt"
	"go/ast"
	"go/token"
	"sort"
	"strings"

	misspelllib "github.com/golangci/misspell"
	"golang.org/x/tools/go/analysis"
)

var Analyzer = &analysis.Analyzer{
	Name: "misspell",
	Doc:  "Report commonly misspelled English words in comments.",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	replacer := misspelllib.New()
	for _, f := range pass.Files {
		if err := checkFile(pass, replacer, f); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func checkFile(pass *analysis.Pass, replacer *misspelllib.Replacer, file *ast.File) error {
	tf := pass.Fset.File(file.FileStart)
	src, err := pass.ReadFile(tf.Name())
	if err != nil {
		return err
	}
	text := string(src)
	_, diffs := replacer.ReplaceGo(text)
	if len(diffs) == 0 {
		return nil
	}
	// ReplaceGo rechecks entire changed lines, including code next to comments.
	comments := proseComments(file, tf, text)
	for _, d := range diffs {
		if d.Line < 1 || d.Line > tf.LineCount() || d.Column < 0 {
			continue
		}
		start := tf.Offset(tf.LineStart(d.Line)) + d.Column
		if !comments.contains(text, start, d.Original) {
			continue
		}
		pos := tf.Pos(start)
		end := pos + token.Pos(len(d.Original))
		pass.Report(analysis.Diagnostic{
			Pos:     pos,
			End:     end,
			Message: fmt.Sprintf("%q is a misspelling of %q", d.Original, d.Corrected),
			SuggestedFixes: []analysis.SuggestedFix{{
				Message:   fmt.Sprintf("replace %q with %q", d.Original, d.Corrected),
				TextEdits: []analysis.TextEdit{{Pos: pos, End: end, NewText: []byte(d.Corrected)}},
			}},
		})
	}
	return nil
}

type commentSpan struct{ start, end int }

type commentSpans []commentSpan

func (spans commentSpans) contains(src string, start int, word string) bool {
	i := sort.Search(len(spans), func(i int) bool { return spans[i].end > start })
	return i < len(spans) && start >= spans[i].start && strings.HasPrefix(src[start:spans[i].end], word)
}

func proseComments(file *ast.File, tf *token.File, src string) commentSpans {
	preambles := cgoPreambles(file)
	var spans commentSpans
	for _, group := range file.Comments {
		if preambles[group] {
			continue
		}
		for _, c := range group.List {
			if directive(c.Text) {
				continue
			}
			start := tf.Offset(c.Pos())
			// The parser strips carriage returns from Comment.Text. Its length
			// does not give the physical end of a multi-line CRLF comment.
			if start < len(src) {
				spans = append(spans, commentSpan{start, start + commentEnd(src[start:])})
			}
		}
	}
	return spans
}

func commentEnd(src string) int {
	if strings.HasPrefix(src, "/*") {
		if i := strings.Index(src[2:], "*/"); i >= 0 {
			return i + 4
		}
		return 0
	}
	if strings.HasPrefix(src, "//") {
		line, _, _ := strings.Cut(src, "\n")
		return len(line)
	}
	return 0
}

func directive(text string) bool {
	return strings.HasPrefix(text, "//go:") || strings.HasPrefix(strings.TrimSpace(text[2:]), "+build") ||
		strings.HasPrefix(text, "//line ") || strings.HasPrefix(text, "/*line ") || strings.HasPrefix(text, "//export ")
}

func cgoPreambles(file *ast.File) map[*ast.CommentGroup]bool {
	preambles := make(map[*ast.CommentGroup]bool)
	for _, decl := range file.Decls {
		imp, ok := decl.(*ast.GenDecl)
		if !ok || imp.Tok != token.IMPORT {
			continue
		}
		for _, spec := range imp.Specs {
			s, ok := spec.(*ast.ImportSpec)
			if !ok || !isCgoImport(s) {
				continue
			}
			preambles[s.Doc] = true
			if !imp.Lparen.IsValid() {
				preambles[imp.Doc] = true
			}
		}
	}
	return preambles
}

func isCgoImport(s *ast.ImportSpec) bool {
	return s.Path.Value == `"C"` || s.Path.Value == "`C`"
}

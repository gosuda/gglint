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
	var trigrams sourceTrigrams
	sources := make([][]byte, 0, len(pass.Files))
	var readErr error
	for _, file := range pass.Files {
		tf := pass.Fset.File(file.FileStart)
		src, err := pass.ReadFile(tf.Name())
		if err != nil {
			readErr = err
			break
		}
		sources = append(sources, src)
		trigrams.addSource(src)
	}
	if candidates := trigrams.candidatePairs(); len(candidates) > 0 {
		replacer := &misspelllib.Replacer{Replacements: candidates}
		replacer.Compile()
		for i, file := range pass.Files[:len(sources)] {
			checkFile(pass, replacer, file, sources[i])
		}
	}
	return nil, readErr
}

const (
	foldedBits     = 5
	trigramWidth   = 3
	foldedByteMask = (1 << foldedBits) - 1
)

type sourceTrigrams [1 << (foldedBits * trigramWidth) / 64]uint64

func foldedTrigram(a, b, c byte) (word int, mask uint64) {
	index := int(a&foldedByteMask)<<(2*foldedBits) | int(b&foldedByteMask)<<foldedBits | int(c&foldedByteMask)
	return index / 64, uint64(1) << (index % 64)
}

func (trigrams *sourceTrigrams) addSource(src []byte) {
	for i := 0; i+trigramWidth <= len(src); i++ {
		word, mask := foldedTrigram(src[i], src[i+1], src[i+2])
		trigrams[word] |= mask
	}
}

func (trigrams *sourceTrigrams) containsKey(key string) bool {
	for i := 0; i+trigramWidth <= len(key); i++ {
		word, mask := foldedTrigram(key[i], key[i+1], key[i+2])
		if trigrams[word]&mask == 0 {
			return false
		}
	}
	return true
}

func (trigrams *sourceTrigrams) candidatePairs() []string {
	var pairs []string
	for i := 0; i+1 < len(misspelllib.DictMain); i += 2 {
		if trigrams.containsKey(misspelllib.DictMain[i]) {
			pairs = append(pairs, misspelllib.DictMain[i], misspelllib.DictMain[i+1])
		}
	}
	return pairs
}

func checkFile(pass *analysis.Pass, replacer *misspelllib.Replacer, file *ast.File, src []byte) {
	tf := pass.Fset.File(file.FileStart)
	text := string(src)
	_, diffs := replacer.ReplaceGo(text)
	if len(diffs) == 0 {
		return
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

package finding

import (
	"context"
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type rawStringSpan struct {
	start, end int
}

type lexicalContext struct {
	root   string
	right  string
	source map[string]lexicalFile
	dest   map[string]lexicalFile
}

type lexicalFile struct {
	lines   []string
	offsets []int
	spans   []rawStringSpan
	ok      bool
}

func newLexicalContext(root, right string) *lexicalContext {
	return &lexicalContext{
		root:   root,
		right:  right,
		source: make(map[string]lexicalFile),
		dest:   make(map[string]lexicalFile),
	}
}

func newLexicalFile(data []byte, ok bool) lexicalFile {
	lines := byteLines(data)
	return lexicalFile{lines: lines, offsets: lineOffsets(lines), spans: rawStringSpans(lines), ok: ok}
}

func (l *lexicalContext) sourceFile(ctx context.Context, path string) lexicalFile {
	if file, ok := l.source[path]; ok {
		return file
	}
	data, err := gitOutput(ctx, l.root, "cat-file", "blob", l.right+":"+path)
	file := newLexicalFile(data, err == nil)
	l.source[path] = file
	return file
}

func (l *lexicalContext) destFile(path string) lexicalFile {
	if file, ok := l.dest[path]; ok {
		return file
	}
	data, err := os.ReadFile(filepath.Join(l.root, filepath.FromSlash(path)))
	file := newLexicalFile(data, err == nil)
	l.dest[path] = file
	return file
}

func byteLines(data []byte) []string {
	return strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
}

func rawStringSpans(lines []string) []rawStringSpan {
	src := strings.Join(lines, "\n")
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	var scan scanner.Scanner
	scan.Init(file, []byte(src), nil, 0)
	var spans []rawStringSpan
	for {
		pos, tok, lit := scan.Scan()
		if tok == token.EOF {
			return spans
		}
		if tok != token.STRING || !strings.HasPrefix(lit, "`") {
			continue
		}
		start := file.Offset(pos)
		end := len(src)
		if closing := strings.IndexByte(src[start+1:], '`'); closing >= 0 {
			end = start + closing + 2
		}
		spans = append(spans, rawStringSpan{start: start, end: end})
	}
}

func lineOffsets(lines []string) []int {
	offsets := make([]int, len(lines))
	for i := 1; i < len(lines); i++ {
		offsets[i] = offsets[i-1] + len(lines[i-1]) + 1
	}
	return offsets
}

func insideRawString(spans []rawStringSpan, start, length int) bool {
	end := start + length
	return slices.ContainsFunc(spans, func(span rawStringSpan) bool {
		return span.start < start && end < span.end
	})
}

func rawStringContentSurvives(ctx context.Context, mapping editMapping, sourceOffset, destOffset int) bool {
	if mapping.lexical == nil || sourceOffset >= len(mapping.edit.sourceLines) || destOffset >= len(mapping.edit.destLines) {
		return false
	}
	needle, _, ok := rawStringNeedle(ctx, mapping, sourceOffset)
	if ok {
		return rawStringNeedleInDest(needle, mapping, destOffset)
	}
	return rawOpeningSurvives(ctx, mapping, sourceOffset, destOffset)
}

func rawOpeningSurvives(ctx context.Context, mapping editMapping, sourceOffset, destOffset int) bool {
	sourceLine := mapping.edit.sourceLines[sourceOffset]
	sourceLineIndex := mapping.edit.sourceStart + sourceOffset - 1
	sourceFile := mapping.lexical.sourceFile(ctx, mapping.file.source)
	if !sourceFile.ok || !lineMatches(sourceFile.lines, sourceLineIndex, sourceLine) {
		return false
	}
	sourcePrefix, ok := rawOpeningPrefix(sourceFile, sourceLineIndex, sourceLine, true)
	if !ok {
		return false
	}
	destLine := mapping.edit.destLines[destOffset]
	destLineIndex := mapping.edit.destStart + destOffset - 1
	destFile := mapping.lexical.destFile(mapping.file.dest)
	if !destFile.ok || !lineMatches(destFile.lines, destLineIndex, destLine) {
		return false
	}
	destPrefix, ok := rawOpeningPrefix(destFile, destLineIndex, destLine, false)
	if !ok {
		return false
	}
	needles := nonCommentTokens(scanContentTokens(strings.TrimSpace(sourcePrefix)))
	if len(needles) == 0 {
		return false
	}
	if !commentsSurvive(mapping.requiredComments, commentTokens(scanContentTokens(strings.TrimSpace(destLine)))) {
		return false
	}
	return tokenSequenceContained(needles, nonCommentTokens(scanContentTokens(strings.TrimSpace(destPrefix))))
}

func rawOpeningPrefix(file lexicalFile, lineIndex int, line string, multiline bool) (string, bool) {
	base := file.offsets[lineIndex]
	lineEnd := base + len(line)
	for _, span := range file.spans {
		if span.start >= base && span.start < lineEnd && (!multiline || span.end > lineEnd) {
			return line[:span.start-base], true
		}
	}
	return "", false
}

func rawStringNeedle(ctx context.Context, mapping editMapping, sourceOffset int) (needle string, rawOnly, ok bool) {
	sourceLine := mapping.edit.sourceLines[sourceOffset]
	sourceLineIndex := mapping.edit.sourceStart + sourceOffset - 1
	sourceFile := mapping.lexical.sourceFile(ctx, mapping.file.source)
	if !sourceFile.ok || !lineMatches(sourceFile.lines, sourceLineIndex, sourceLine) {
		return "", false, false
	}
	needle, needleAt, ok := rawStringLineSegment(sourceFile, sourceLineIndex, sourceLine)
	if !ok {
		return "", false, false
	}
	sourceBase := sourceFile.offsets[sourceLineIndex]
	if !insideRawString(sourceFile.spans, sourceBase+needleAt, len(needle)) {
		return "", false, false
	}
	return needle, needleAt == 0 && len(needle) == len(sourceLine), true
}

func rawStringNeedleInDest(needle string, mapping editMapping, destOffset int) bool {
	destLine := mapping.edit.destLines[destOffset]
	destLineIndex := mapping.edit.destStart + destOffset - 1
	destFile := mapping.lexical.destFile(mapping.file.dest)
	if !destFile.ok || !lineMatches(destFile.lines, destLineIndex, destLine) {
		return false
	}
	destBase := destFile.offsets[destLineIndex]
	for _, at := range tokenTextIndexes(destLine, needle) {
		if insideRawString(destFile.spans, destBase+at, len(needle)) {
			return true
		}
	}
	return false
}

func rawStringLineSegment(file lexicalFile, lineIndex int, line string) (segment string, offset int, ok bool) {
	base := file.offsets[lineIndex]
	end := base + len(line)
	bestStart, bestEnd := -1, -1
	for _, span := range file.spans {
		start := max(span.start+1, base)
		spanEnd := min(span.end-1, end)
		if start < spanEnd && spanEnd-start > bestEnd-bestStart {
			bestStart, bestEnd = start, spanEnd
		}
	}
	if bestStart < 0 {
		return "", 0, false
	}
	start := bestStart - base
	return line[start : start+bestEnd-bestStart], start, true
}

func lineMatches(lines []string, index int, want string) bool {
	return index >= 0 && index < len(lines) && lines[index] == want
}

func tokenTextIndexes(text, needle string) []int {
	var out []int
	for offset := 0; ; {
		at := strings.Index(text[offset:], needle)
		if at < 0 {
			return out
		}
		at += offset
		before := at == 0 || !isTokenRuneBefore(text, at)
		afterAt := at + len(needle)
		after := afterAt == len(text) || !isTokenRuneAt(text, afterAt)
		if before && after {
			out = append(out, at)
		}
		offset = at + 1
	}
}

func isTokenRuneBefore(text string, at int) bool {
	r, _ := utf8.DecodeLastRuneInString(text[:at])
	return isTokenRune(r)
}

func isTokenRuneAt(text string, at int) bool {
	r, _ := utf8.DecodeRuneInString(text[at:])
	return isTokenRune(r)
}

func isTokenRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

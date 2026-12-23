package finding

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestShortenedAlignmentIsReusedPerReplacement(t *testing.T) {
	t.Parallel()
	edit := diffHunk{
		sourceLines: []string{"panic(\"ready\")"},
		destLines:   []string{"panic(\"ready\")"},
	}
	alignment := new(shortenedAlignment)
	firstLine, applicable, ok := alignedShortenedDestination(t.Context(), edit, 0, alignment)
	if !applicable || !ok {
		t.Fatal("initial alignment did not apply")
	}
	edit.sourceLines = []string{"println(\"different\")", "println(\"different\")"}
	secondLine, applicable, ok := alignedShortenedDestination(t.Context(), edit, 0, alignment)
	if !applicable || !ok {
		t.Fatal("cached alignment did not apply")
	}
	if secondLine != firstLine {
		t.Fatalf("alignment was recomputed for the same replacement: first %d, second %d", firstLine, secondLine)
	}
}

type cancelAfterErrCalls struct {
	calls int
	limit int
}

func (ctx *cancelAfterErrCalls) Deadline() (deadline time.Time, ok bool) {
	return time.Time{}, false
}

func (ctx *cancelAfterErrCalls) Done() <-chan struct{} {
	return nil
}

func (ctx *cancelAfterErrCalls) Err() error {
	ctx.calls++
	if ctx.calls >= ctx.limit {
		return context.Canceled
	}
	return nil
}

func (ctx *cancelAfterErrCalls) Value(any) any {
	return nil
}

func TestTokenAlignmentStopsWhenCanceled(t *testing.T) {
	t.Parallel()
	source := make([]flatContentToken, 200)
	dest := make([]flatContentToken, 200)
	for i := range source {
		source[i] = flatContentToken{text: fmt.Sprintf("s%d", i)}
		dest[i] = flatContentToken{text: fmt.Sprintf("d%d", i)}
	}
	ctx := &cancelAfterErrCalls{limit: 100}
	if pairs, ok := lcsTokenPairs(ctx, source, dest); ok || pairs != nil {
		t.Fatalf("canceled alignment completed with %d pairs", len(pairs))
	}
}

func TestShortenedAlignmentDoesNotCacheCancellation(t *testing.T) {
	t.Parallel()
	edit := diffHunk{
		sourceLines: []string{"panic(\"ready\")"},
		destLines:   []string{"panic(\"ready\")"},
	}
	alignment := new(shortenedAlignment)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if alignment.compute(ctx, edit) {
		t.Fatal("canceled alignment completed")
	}
	if alignment.computed {
		t.Fatal("canceled alignment was cached as complete")
	}
	if !alignment.compute(context.Background(), edit) {
		t.Fatal("uncanceled retry did not compute alignment")
	}
}

func TestAlignmentTokensNormalizeRawLiteralBoundaries(t *testing.T) {
	t.Parallel()
	source := flattenContentTokens([]string{"panic(`"})
	dest := flattenContentTokens([]string{"panic(`TODO`)"})
	if len(source) != 3 || len(dest) != 4 {
		t.Fatalf("unexpected token counts: source=%v dest=%v", source, dest)
	}
	boundaryScore := alignmentMatchScore(source[2], dest[2])
	if boundaryScore == 0 {
		t.Fatalf("raw opening boundary does not match compact literal boundary: %q vs %q", source[2].text, dest[2].text)
	}
	if exact := alignmentMatchScore(dest[2], dest[2]); exact <= boundaryScore {
		t.Fatalf("exact raw literal score %d does not prefer boundary score %d", exact, boundaryScore)
	}
	if dest[2].text != "`TODO`" {
		t.Fatalf("complete raw literal was not atomic: %v", dest)
	}
	if alignmentMatchScore(flatContentToken{text: "`Z`"}, dest[2]) != 0 {
		t.Fatal("distinct complete raw literals matched")
	}
}

func TestSelectedLineMappingReturnsCancellation(t *testing.T) {
	t.Parallel()
	selected := []diffHunk{{destStart: 1, destCount: 1, sourceLines: []string{`panic("ready")`}, destLines: []string{`panic("TODO")`}}}
	edits := []diffHunk{{sourceStart: 1, sourceCount: 2, destStart: 1, destCount: 1, sourceLines: []string{`panic("TODO")`, `panic("TODO")`}, destLines: []string{`panic("TODO")`}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := mapSelectedLines(ctx, selected, edits, nil, filePatch{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("mapSelectedLines error %v, want context.Canceled", err)
	}
}

func TestOpenBlockAcrossLinesIgnoresRawStringBraces(t *testing.T) {
	t.Parallel()
	lines := []string{
		"if a {",
		"println(`",
		"} else {",
		"`)",
		"println(1); panic(\"TODO\")",
		"}",
	}
	headerTokens := nonCommentTokens(scanContentTokens(lines[0]))
	headers := tokenSubsequenceSpans([]string{"if", "a", "{"}, headerTokens)
	if len(headers) != 1 {
		t.Fatalf("header matches = %d", len(headers))
	}
	needle := nonCommentTokens(scanContentTokens("panic(\"TODO\")"))
	if !openBlockAcrossLines(lines, 0, headers[0], 4, needle) {
		t.Fatalf("raw string braces closed the enclosing block")
	}
}

func TestOpenBlockContainsUsesControlBraceAfterCompositeLiteral(t *testing.T) {
	t.Parallel()
	tokens := nonCommentTokens(scanContentTokens("if a == ([1]int{1}) { panic(\"TODO\") }"))
	headerNeedle := nonCommentTokens(scanContentTokens("if a == ([1]int{1}) {"))
	headers := tokenSubsequenceSpans(headerNeedle, tokens)
	needles := tokenSequenceSpans(nonCommentTokens(scanContentTokens("panic(\"TODO\")")), tokens)
	if len(headers) == 0 || len(needles) == 0 {
		t.Fatalf("header matches = %d, needle matches = %d", len(headers), len(needles))
	}
	if !openBlockContains(tokens, headers[0], needles[0]) {
		t.Fatalf("composite literal brace closed the control block before the call")
	}
}

func TestPositionedTokensAndControlBlocksUsePhysicalLines(t *testing.T) {
	t.Parallel()
	lines := []string{
		"package p",
		"//line virtual.go:1000",
		"func f() {",
		"\tif v {",
		"\t\tprintln(v)",
		"\t}",
		"}",
	}
	tokens := scanPositionedTokenLines(lines)
	if len(tokens[3]) == 0 {
		t.Fatalf("physical line 4 has no tokens: %#v", tokens)
	}
	blocks, ok := parseControlBlocks(lines)
	if !ok || len(blocks) == 0 {
		t.Fatalf("control blocks did not parse: %v %v", blocks, ok)
	}
	if blocks[len(blocks)-1].start.line != 4 {
		t.Fatalf("inner control start line = %d, want physical line 4", blocks[len(blocks)-1].start.line)
	}
}

func TestTokenSubsequenceCompletesTwoTokenHeader(t *testing.T) {
	t.Parallel()
	haystack := nonCommentTokens(scanContentTokens("for { panic(\"TODO\") }"))
	spans := tokenSubsequenceSpans([]string{"for", "{"}, haystack)
	if len(spans) != 1 || spans[0] != (tokenSeqRange{start: 0, end: 2}) {
		t.Fatalf("two-token header spans = %#v", spans)
	}
}

func TestTokenSubsequenceBoundsFailedSearch(t *testing.T) {
	t.Parallel()
	needles := make([]string, 30)
	for i := range needles {
		needles[i] = "x"
	}
	needles[len(needles)-1] = "missing"
	haystack := make([]string, 80)
	for i := range haystack {
		haystack[i] = "x"
	}
	if spans := tokenSubsequenceSpans(needles, haystack); len(spans) != 0 {
		t.Fatalf("impossible subsequence matched %d spans", len(spans))
	}
}

func TestContextSequenceFindsLaterHeaderAfterIncompleteStart(t *testing.T) {
	t.Parallel()
	header := "if cfg.a && cfg.b && cfg.c && stop {"
	tokens := nonCommentTokens(scanContentTokens(header))
	candidate := nonCommentTokens(scanContentTokens("if cfg.a && cfg.b && cfg.c && wrong { cleanup() }; fmt.Printf(\"%d\", \"oops\"); println(\"next\"); " + header + " println(cfg.a) }"))
	needle := nonCommentTokens(scanContentTokens("fmt.Printf(\"%d\", \"oops\")"))
	if !contextSequenceOrdered(tokens, candidate, needle, false) {
		t.Fatal("following header after an incomplete earlier start did not count as context")
	}
}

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

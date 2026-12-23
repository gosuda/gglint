package finding

import (
	"context"
	"slices"
	"strings"
)

func alignedShortenedMatch(ctx context.Context, edit diffHunk, offset int, needle string, matches []int, alignment *shortenedAlignment) (hunk, bool, bool) {
	if !hasDuplicateLine(edit.sourceLines, offset, needle) && len(matches) <= 1 {
		return hunk{}, false, false
	}
	if winner, decisive := contextualShortenedMatch(edit, offset, needle, matches); decisive {
		return hunk{edit.destStart + winner, 1}, true, true
	}
	aligned, applicable, ok := alignedShortenedDestination(ctx, edit, offset, alignment)
	if !applicable {
		return hunk{}, false, false
	}
	if !ok || !slices.Contains(matches, aligned) {
		return hunk{}, true, false
	}
	return hunk{edit.destStart + aligned, 1}, true, true
}

func contextualShortenedMatch(edit diffHunk, offset int, needle string, matches []int) (winner int, decisive bool) {
	bestScore := 0
	bestCount := 0
	distinguishes := false
	for _, match := range matches {
		score, distinguished := shortenedContextScore(edit, offset, match, needle)
		if score > bestScore {
			bestScore = score
			bestCount = 1
			winner = match
			distinguishes = distinguished
		} else if score == bestScore {
			bestCount++
			distinguishes = false
		}
	}
	return winner, bestScore > 0 && bestCount == 1 && distinguishes
}

func shortenedContextScore(edit diffHunk, sourceOffset, destOffset int, needle string) (score int, distinguished bool) {
	precedingScore, precedingDistinguished := directionalContextScore(edit, sourceOffset, destOffset, needle, true)
	followingScore, followingDistinguished := directionalContextScore(edit, sourceOffset, destOffset, needle, false)
	headerScore, headerDistinguished := blockHeaderScore(edit, sourceOffset, destOffset, needle)
	return precedingScore + followingScore + headerScore,
		precedingDistinguished || followingDistinguished || headerDistinguished
}

func directionalContextScore(edit diffHunk, sourceOffset, destOffset int, needle string, before bool) (score int, distinguished bool) {
	contexts := precedingContextTokens(edit.sourceLines, sourceOffset, needle, 2)
	if !before {
		contexts = followingContextTokens(edit.sourceLines, sourceOffset, needle, 2)
	}
	for depth, tokens := range contexts {
		if !contextTokensNear(tokens, edit.destLines, destOffset, before, needle) {
			continue
		}
		score += 2 - depth
		if distinguishingContext(edit.sourceLines, sourceOffset, needle, depth, before, tokens) {
			distinguished = true
		}
	}
	return score, distinguished
}

func blockHeaderScore(edit diffHunk, sourceOffset, destOffset int, needle string) (score int, distinguished bool) {
	tokens := enclosingBlockHeader(edit.sourceLines, sourceOffset, needle)
	if len(tokens) == 0 || !contextTokensNear(tokens, edit.destLines, destOffset, true, needle) {
		return 0, false
	}
	return 1, distinguishingBlockHeader(edit.sourceLines, sourceOffset, needle, tokens)
}

func enclosingBlockHeader(lines []string, offset int, needle string) []string {
	depth := 0
	for at := offset - 1; at >= 0; at-- {
		all := nonCommentTokens(scanContentTokens(strings.TrimSpace(lines[at])))
		if len(all) == 0 {
			continue
		}
		tokens := contextLineTokens(lines[at], needle)
		if depth == 0 && blockHeader(tokens) {
			return tokens
		}
		if len(tokens) != 0 && tokens[0] == "func" {
			return nil
		}
		depth += tokenCount(all, "}") - tokenCount(all, "{")
		if depth < 0 {
			depth = 0
		}
	}
	return nil
}

func tokenCount(tokens []string, needle string) int {
	count := 0
	for _, token := range tokens {
		if token == needle {
			count++
		}
	}
	return count
}

func blockHeader(tokens []string) bool {
	if len(tokens) == 0 {
		return false
	}
	switch tokens[0] {
	case "if", "for", "switch", "select", "else":
		return slices.Contains(tokens, "{")
	case "case", "default":
		return slices.Contains(tokens, ":")
	}
	return false
}

func distinguishingBlockHeader(lines []string, offset int, needle string, tokens []string) bool {
	for other, line := range lines {
		if other == offset || strings.TrimSpace(line) != needle {
			continue
		}
		if slices.Equal(tokens, enclosingBlockHeader(lines, other, needle)) {
			return false
		}
	}
	return true
}

func distinguishingContext(lines []string, offset int, needle string, depth int, before bool, tokens []string) bool {
	for other, line := range lines {
		if other == offset || strings.TrimSpace(line) != needle {
			continue
		}
		otherTokens := contextAtDepth(lines, other, needle, depth, before)
		if slices.Equal(tokens, otherTokens) {
			return false
		}
	}
	return true
}

func contextAtDepth(lines []string, offset int, needle string, depth int, before bool) []string {
	var contexts [][]string
	if before {
		contexts = precedingContextTokens(lines, offset, needle, depth+1)
	} else {
		contexts = followingContextTokens(lines, offset, needle, depth+1)
	}
	if depth >= len(contexts) {
		return nil
	}
	return contexts[depth]
}

func precedingContextTokens(lines []string, offset int, needle string, limit int) [][]string {
	var contexts [][]string
	for at := offset - 1; at >= 0 && len(contexts) < limit; at-- {
		if contextLineBarrier(lines[at]) {
			break
		}
		if tokens := contextLineTokens(lines[at], needle); len(tokens) != 0 {
			contexts = append(contexts, tokens)
		}
	}
	return contexts
}

func followingContextTokens(lines []string, offset int, needle string, limit int) [][]string {
	var contexts [][]string
	for at := offset + 1; at < len(lines) && len(contexts) < limit; at++ {
		if contextLineBarrier(lines[at]) {
			break
		}
		if tokens := contextLineTokens(lines[at], needle); len(tokens) != 0 {
			contexts = append(contexts, tokens)
		}
	}
	return contexts
}

func contextLineBarrier(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	tokens := nonCommentTokens(scanContentTokens(trimmed))
	if len(tokens) == 0 || hasMeaningfulToken(tokens) {
		return false
	}
	return slices.Contains(tokens, "}") || slices.Contains(tokens, ")")
}

func contextLineTokens(line, needle string) []string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || trimmed == needle {
		return nil
	}
	tokens := nonCommentTokens(scanContentTokens(trimmed))
	if !hasMeaningfulToken(tokens) {
		return nil
	}
	return tokens
}

func contextTokensNear(tokens, lines []string, offset int, before bool, needle string) bool {
	if offset < 0 || offset >= len(lines) {
		return false
	}
	candidate := nonCommentTokens(scanContentTokens(strings.TrimSpace(lines[offset])))
	if tokenSequenceContained(tokens, candidate) {
		return true
	}
	needleTokens := nonCommentTokens(scanContentTokens(needle))
	if len(candidate) > len(needleTokens) {
		return false
	}
	for distance := 1; distance <= 2; distance++ {
		if contextTokensAt(tokens, lines, neighborLineIndex(offset, distance, before)) {
			return true
		}
	}
	return false
}

func neighborLineIndex(offset, distance int, before bool) int {
	if before {
		return offset - distance
	}
	return offset + distance
}

func contextTokensAt(tokens, lines []string, at int) bool {
	if at < 0 || at >= len(lines) {
		return false
	}
	haystack := nonCommentTokens(scanContentTokens(strings.TrimSpace(lines[at])))
	return tokenSequenceContained(tokens, haystack)
}

func hasDuplicateLine(lines []string, offset int, needle string) bool {
	for at, line := range lines {
		if at != offset && strings.TrimSpace(line) == needle {
			return true
		}
	}
	return false
}

func survivingLineOrdinal(ctx context.Context, edit diffHunk, offset int, needle string, mapping editMapping) int {
	ordinal := 0
	for prior := range offset {
		if strings.TrimSpace(edit.sourceLines[prior]) != needle {
			continue
		}
		priorMapping := mapping
		priorMapping.requiredComments = nil
		if len(survivingDestinationLines(ctx, needle, edit, priorMapping, prior)) > 0 {
			ordinal++
		}
	}
	return ordinal
}

type flatContentToken struct {
	text string
	line int
}

type shortenedAlignment struct {
	computed bool
	source   []flatContentToken
	dest     []flatContentToken
	bySource map[int]int
}

func alignedShortenedDestination(ctx context.Context, edit diffHunk, offset int, alignment *shortenedAlignment) (destLine int, applicable, ok bool) {
	if !alignment.compute(ctx, edit) {
		return 0, true, false
	}
	meaningful := meaningfulTokenIndexes(alignment.source, offset)
	if len(meaningful) == 0 {
		return 0, false, false
	}
	destLine = -1
	for _, sourceIndex := range meaningful {
		destIndex, aligned := alignment.bySource[sourceIndex]
		if !aligned {
			return 0, true, false
		}
		line := alignment.dest[destIndex].line
		if destLine == -1 {
			destLine = line
		} else if destLine != line {
			return 0, true, false
		}
	}
	return destLine, true, true
}

func (a *shortenedAlignment) compute(ctx context.Context, edit diffHunk) bool {
	if a.computed {
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	source := flattenContentTokens(edit.sourceLines)
	dest := flattenContentTokens(edit.destLines)
	pairs, ok := lcsTokenPairs(ctx, source, dest)
	if !ok {
		return false
	}
	bySource := make(map[int]int, len(pairs))
	for _, pair := range pairs {
		bySource[pair[0]] = pair[1]
	}
	a.source = source
	a.dest = dest
	a.bySource = bySource
	a.computed = true
	return true
}

func flattenContentTokens(lines []string) []flatContentToken {
	var out []flatContentToken
	for line, text := range lines {
		for _, token := range scanContentTokens(strings.TrimSpace(text)) {
			if !token.comment {
				out = append(out, alignmentFlatTokens(token.text, line)...)
			}
		}
	}
	return out
}

func alignmentFlatTokens(text string, line int) []flatContentToken {
	return []flatContentToken{{text: text, line: line}}
}

func alignmentTokensMatch(source, dest flatContentToken) bool {
	if source.text == dest.text {
		return true
	}
	return rawBoundaryAndLiteral(source.text, dest.text) || rawBoundaryAndLiteral(dest.text, source.text)
}

func rawBoundaryAndLiteral(boundary, literal string) bool {
	return boundary == "`" && len(literal) >= 2 && strings.HasPrefix(literal, "`") && strings.HasSuffix(literal, "`")
}

func meaningfulTokenIndexes(tokens []flatContentToken, line int) []int {
	var out []int
	for at, token := range tokens {
		if token.line == line && hasMeaningfulToken([]string{token.text}) {
			out = append(out, at)
		}
	}
	return out
}

func hasMeaningfulToken(tokens []string) bool {
	return slices.ContainsFunc(tokens, func(text string) bool {
		switch text {
		case "{", "}", "(", ")", ",", ";", "`":
			return false
		default:
			return true
		}
	})
}

type tokenSeqRange struct {
	start int
	end   int
}

type tokenAlignment struct {
	source []flatContentToken
	dest   []flatContentToken
	pairs  [][2]int
}

func lcsTokenPairs(ctx context.Context, source, dest []flatContentToken) (pairs [][2]int, ok bool) {
	alignment := tokenAlignment{source: source, dest: dest}
	if !alignment.align(ctx, tokenSeqRange{0, len(source)}, tokenSeqRange{0, len(dest)}) {
		return nil, false
	}
	return alignment.pairs, true
}

func (a *tokenAlignment) align(ctx context.Context, source, dest tokenSeqRange) bool {
	if ctx.Err() != nil || source.start == source.end || dest.start == dest.end {
		return ctx.Err() == nil
	}
	if source.end-source.start == 1 {
		a.appendSingle(source.start, dest)
		return true
	}
	mid := source.start + (source.end-source.start)/2
	split, ok := a.chooseSplit(ctx, source, mid, dest)
	if !ok {
		return false
	}
	if !a.align(ctx, tokenSeqRange{source.start, mid}, tokenSeqRange{dest.start, dest.start + split}) {
		return false
	}
	return a.align(ctx, tokenSeqRange{mid, source.end}, tokenSeqRange{dest.start + split, dest.end})
}

func (a *tokenAlignment) appendSingle(sourceAt int, dest tokenSeqRange) {
	for at := dest.start; at < dest.end; at++ {
		if alignmentTokensMatch(a.source[sourceAt], a.dest[at]) {
			a.pairs = append(a.pairs, [2]int{sourceAt, at})
			return
		}
	}
}

func (a *tokenAlignment) chooseSplit(ctx context.Context, source tokenSeqRange, mid int, dest tokenSeqRange) (int, bool) {
	forward, ok := forwardLCSLengths(ctx, a.source, a.dest, tokenSeqRange{source.start, mid}, tokenSeqRange{dest.start, dest.end})
	if !ok {
		return 0, false
	}
	backward, ok := backwardLCSLengths(ctx, a.source, a.dest, tokenSeqRange{mid, source.end}, tokenSeqRange{dest.start, dest.end})
	if !ok {
		return 0, false
	}
	split := 0
	best := -1
	for at := range forward {
		score := forward[at] + backward[at]
		if score > best {
			best = score
			split = at
		}
	}
	return split, true
}

func forwardLCSLengths(ctx context.Context, source, dest []flatContentToken, sourceRange, destRange tokenSeqRange) ([]int, bool) {
	width := destRange.end - destRange.start + 1
	sourceStart, sourceEnd := sourceRange.start, sourceRange.end
	destStart := destRange.start
	previous := make([]int, width)
	current := make([]int, width)
	for sourceAt := sourceStart; sourceAt < sourceEnd; sourceAt++ {
		if ctx.Err() != nil {
			return nil, false
		}
		current[0] = 0
		for destAt := 1; destAt < width; destAt++ {
			if destAt&63 == 0 && ctx.Err() != nil {
				return nil, false
			}
			switch {
			case alignmentTokensMatch(source[sourceAt], dest[destStart+destAt-1]):
				current[destAt] = previous[destAt-1] + 1
			case previous[destAt] >= current[destAt-1]:
				current[destAt] = previous[destAt]
			default:
				current[destAt] = current[destAt-1]
			}
		}
		previous, current = current, previous
	}
	return previous, true
}

func backwardLCSLengths(ctx context.Context, source, dest []flatContentToken, sourceRange, destRange tokenSeqRange) ([]int, bool) {
	width := destRange.end - destRange.start + 1
	sourceStart, sourceEnd := sourceRange.start, sourceRange.end
	destStart := destRange.start
	previous := make([]int, width)
	current := make([]int, width)
	for sourceAt := sourceEnd - 1; sourceAt >= sourceStart; sourceAt-- {
		if ctx.Err() != nil {
			return nil, false
		}
		current[width-1] = 0
		for destAt := width - 2; destAt >= 0; destAt-- {
			if destAt&63 == 0 && ctx.Err() != nil {
				return nil, false
			}
			switch {
			case alignmentTokensMatch(source[sourceAt], dest[destStart+destAt]):
				current[destAt] = previous[destAt+1] + 1
			case previous[destAt] >= current[destAt+1]:
				current[destAt] = previous[destAt]
			default:
				current[destAt] = current[destAt+1]
			}
		}
		previous, current = current, previous
	}
	return previous, true
}

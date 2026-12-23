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
	if !compactHeaderConsistent(edit, offset, aligned, needle) {
		return hunk{}, true, false
	}
	return hunk{edit.destStart + aligned, 1}, true, true
}

func compactHeaderConsistent(edit diffHunk, sourceOffset, destOffset int, needle string) bool {
	header := enclosingBlockHeader(edit.sourceLines, sourceOffset, needle)
	if len(header) == 0 || destOffset < 0 || destOffset >= len(edit.destLines) {
		return true
	}
	candidate := nonCommentTokens(scanContentTokens(strings.TrimSpace(edit.destLines[destOffset])))
	needleTokens := nonCommentTokens(scanContentTokens(needle))
	if len(candidate) <= len(needleTokens) {
		return true
	}
	return blockHeaderTokensNear(header, edit.destLines, destOffset, needle)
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
		if !directionalContextTokensNear(tokens, edit.destLines, destOffset, before, needle, depth == 0) {
			break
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
	if len(tokens) == 0 || !blockHeaderTokensNear(tokens, edit.destLines, destOffset, needle) {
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

func blockHeaderTokensNear(tokens, lines []string, offset int, needle string) bool {
	if offset < 0 || offset >= len(lines) {
		return false
	}
	positionedLines := scanPositionedTokenLines(lines)
	tokenLines := positionedTokenTexts(positionedLines)
	candidate := tokenLines[offset]
	needleTokens := nonCommentTokens(scanContentTokens(needle))
	if contextSequenceOrdered(tokens, candidate, needleTokens, true) {
		return true
	}
	if !slices.Contains(tokens, "{") {
		return contextTokensNear(tokens, lines, offset, true, needle)
	}
	for lineAt := offset - 1; lineAt >= 0; lineAt-- {
		for _, header := range tokenSubsequenceSpans(tokens, tokenLines[lineAt]) {
			scan := blockScan{
				lines:           lines,
				positionedLines: positionedLines,
				tokenLines:      tokenLines,
				headerLine:      lineAt,
				header:          header,
				needleLine:      offset,
				needleTokens:    needleTokens,
			}
			if scan.open() {
				return true
			}
		}
	}
	return false
}

func openBlockAcrossLines(lines []string, headerLine int, header tokenSeqRange, needleLine int, needleTokens []string) bool {
	positionedLines := scanPositionedTokenLines(lines)
	scan := blockScan{
		lines:           lines,
		positionedLines: positionedLines,
		tokenLines:      positionedTokenTexts(positionedLines),
		headerLine:      headerLine,
		header:          header,
		needleLine:      needleLine,
		needleTokens:    needleTokens,
	}
	return scan.open()
}

type blockScan struct {
	lines           []string
	positionedLines [][]positionedContentToken
	tokenLines      [][]string
	headerLine      int
	header          tokenSeqRange
	needleLine      int
	needleTokens    []string
}

type blockScanState struct {
	depth    int
	controls []int
}

func (scan blockScan) open() bool {
	headerTokens := scan.tokenLines[scan.headerLine]
	opening := openingBraceIndex(headerTokens, scan.header)
	if opening == len(headerTokens) {
		return false
	}
	needleSpans := tokenSequenceSpans(scan.needleTokens, scan.tokenLines[scan.needleLine])
	if parsed, contains := controlOwnership(scan.lines, scan.positionedLines, scan.headerLine, opening, scan.needleLine, needleSpans); parsed {
		return contains
	}
	state := blockScanState{}
	for lineAt := scan.headerLine; lineAt <= scan.needleLine; lineAt++ {
		start, end := scanBounds(lineAt, scan.headerLine, scan.header, scan.needleLine, scan.needleTokens, scan.tokenLines[lineAt])
		if lineAt == scan.headerLine && start < opening {
			start = opening
		}
		var open bool
		state, open = scan.scanLine(lineAt, opening, start, end, state)
		if !open {
			return false
		}
	}
	return state.depth > 0 && len(state.controls) == 0
}

func (scan blockScan) scanLine(lineAt, opening, start, end int, state blockScanState) (blockScanState, bool) {
	tokens := scan.tokenLines[lineAt]
	for at := start; at < end; at++ {
		switch tokens[at] {
		case "{":
			state.depth++
			if (lineAt != scan.headerLine || at != opening) && controlOpeningAt(scan.tokenLines, lineAt, at) {
				state.controls = append(state.controls, state.depth)
			}
		case "}":
			state.depth--
			state.controls = openControlsAtDepth(state.controls, state.depth)
		}
		if state.depth == 0 {
			return state, false
		}
	}
	return state, true
}

func openControlsAtDepth(controls []int, depth int) []int {
	for len(controls) != 0 && controls[len(controls)-1] > depth {
		controls = controls[:len(controls)-1]
	}
	return controls
}

func controlOpeningAt(tokenLines [][]string, line, open int) bool {
	for lineAt := line; lineAt >= 0 && lineAt >= line-8; lineAt-- {
		start := len(tokenLines[lineAt]) - 1
		if lineAt == line {
			start = open - 1
		}
		segment, boundary := backwardControlSegment(tokenLines[lineAt], start)
		if len(segment) != 0 {
			return isControlKeyword(segment[0])
		}
		if boundary {
			return false
		}
	}
	return false
}

func backwardControlSegment(tokens []string, start int) (segment []string, boundary bool) {
	for at := start; at >= 0; at-- {
		if tokens[at] == ";" || tokens[at] == "{" || tokens[at] == "}" {
			return segment, true
		}
		segment = append([]string{tokens[at]}, segment...)
	}
	return segment, false
}

func isControlKeyword(token string) bool {
	switch token {
	case "if", "for", "switch", "select", "else":
		return true
	}
	return false
}

func openingBraceIndex(tokens []string, header tokenSeqRange) int {
	for at := min(header.end, len(tokens)) - 1; at >= header.start; at-- {
		if tokens[at] == "{" {
			return at
		}
	}
	return len(tokens)
}

func scanBounds(lineAt, headerLine int, header tokenSeqRange, needleLine int, needleTokens, tokens []string) (start, end int) {
	start = 0
	if lineAt == headerLine {
		start = header.start
	}
	end = len(tokens)
	if lineAt == needleLine {
		if needles := tokenSequenceSpans(needleTokens, tokens); len(needles) != 0 {
			end = needles[0].start
		}
	}
	return start, end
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

func directionalContextTokensNear(tokens, lines []string, offset int, before bool, needle string, adjacent bool) bool {
	if !adjacent {
		return contextTokensNear(tokens, lines, offset, before, needle)
	}
	if offset < 0 || offset >= len(lines) {
		return false
	}
	candidate := nonCommentTokens(scanContentTokens(strings.TrimSpace(lines[offset])))
	needleTokens := nonCommentTokens(scanContentTokens(needle))
	if contextSequenceAdjacent(tokens, candidate, needleTokens, before) {
		return true
	}
	if len(candidate) > len(needleTokens) {
		return false
	}
	return contextTokensNear(tokens, lines, offset, before, needle)
}

func contextSequenceAdjacent(tokens, candidate, needleTokens []string, before bool) bool {
	for _, contextSpan := range tokenSequenceSpans(tokens, candidate) {
		for _, needle := range tokenSequenceSpans(needleTokens, candidate) {
			if before && contextSpan.end <= needle.start && onlyStatementSeparators(candidate[contextSpan.end:needle.start]) {
				return true
			}
			if !before && contextSpan.start >= needle.end && onlyStatementSeparators(candidate[needle.end:contextSpan.start]) {
				return true
			}
		}
	}
	return false
}

func onlyStatementSeparators(tokens []string) bool {
	for _, token := range tokens {
		if token != ";" {
			return false
		}
	}
	return true
}

func contextTokensNear(tokens, lines []string, offset int, before bool, needle string) bool {
	if offset < 0 || offset >= len(lines) {
		return false
	}
	candidate := nonCommentTokens(scanContentTokens(strings.TrimSpace(lines[offset])))
	needleTokens := nonCommentTokens(scanContentTokens(needle))
	if contextSequenceOrdered(tokens, candidate, needleTokens, before) {
		return true
	}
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

func contextSequenceOrdered(tokens, candidate, needleTokens []string, before bool) bool {
	if len(tokens) == 0 || len(needleTokens) == 0 {
		return false
	}
	contexts := tokenSequenceSpans(tokens, candidate)
	if blockHeader(tokens) {
		contexts = tokenSubsequenceSpans(tokens, candidate)
	}
	for _, contextSpan := range contexts {
		for _, needle := range tokenSequenceSpans(needleTokens, candidate) {
			if orderedContextMatch(tokens, candidate, contextSpan, needle, before) {
				return true
			}
		}
	}
	return false
}

func orderedContextMatch(tokens, candidate []string, contextSpan, needle tokenSeqRange, before bool) bool {
	if before {
		return contextBeforeNeedle(tokens, candidate, contextSpan, needle)
	}
	return contextSpan.start >= needle.end
}

func contextBeforeNeedle(tokens, candidate []string, contextSpan, needle tokenSeqRange) bool {
	if contextSpan.end > needle.start {
		return false
	}
	return !blockHeader(tokens) || !slices.Contains(tokens, "{") || openBlockContains(candidate, contextSpan, needle)
}

func tokenSubsequenceSpans(needles, haystack []string) []tokenSeqRange {
	if len(needles) == 0 {
		return nil
	}
	var out []tokenSeqRange
	search := &subsequenceSearch{needles: needles, haystack: haystack, limit: 64, work: subsequenceWorkBudget(len(needles), len(haystack))}
	for start, token := range haystack {
		if tokenTextsMatch(token, needles[0]) {
			out = appendSubsequenceAt(out, start, search)
		}
	}
	return out
}

type subsequenceSearch struct {
	needles  []string
	haystack []string
	limit    int
	work     int
}

func subsequenceWorkBudget(needles, haystack int) int {
	budget := needles * haystack * 4
	if budget < 64 {
		return 64
	}
	if budget > 16384 {
		return 16384
	}
	return budget
}

func appendSubsequenceAt(out []tokenSeqRange, start int, search *subsequenceSearch) []tokenSeqRange {
	if len(search.needles) == 1 {
		return append(out, tokenSeqRange{start: start, end: start + 1})
	}
	if start+1 >= len(search.haystack) || !tokenTextsMatch(search.haystack[start+1], search.needles[1]) {
		return out
	}
	return appendSubsequenceTail(out, search, start, 2, start+2)
}

func appendSubsequenceTail(out []tokenSeqRange, search *subsequenceSearch, start, needleAt, tokenAt int) []tokenSeqRange {
	if len(out) >= search.limit {
		return out
	}
	if needleAt == len(search.needles) {
		return append(out, tokenSeqRange{start: start, end: tokenAt})
	}
	for at := tokenAt; at < len(search.haystack) && len(out) < search.limit && search.work > 0; at++ {
		search.work--
		if tokenTextsMatch(search.haystack[at], search.needles[needleAt]) {
			out = appendSubsequenceTail(out, search, start, needleAt+1, at+1)
		}
	}
	return out
}

func tokenTextsMatch(source, dest string) bool {
	return source == dest || rawBoundaryAndLiteral(source, dest) || rawBoundaryAndLiteral(dest, source)
}

func openBlockContains(tokens []string, header, needle tokenSeqRange) bool {
	depth := 0
	var innerControls []int
	opening := openingBraceIndex(tokens, header)
	for at := opening; at < needle.start && at < len(tokens); at++ {
		switch tokens[at] {
		case "{":
			depth++
			if at != opening && controlOpening(tokens, at) {
				innerControls = append(innerControls, depth)
			}
		case "}":
			depth--
			innerControls = openControlsAtDepth(innerControls, depth)
		}
		if depth == 0 {
			return false
		}
	}
	return depth > 0 && len(innerControls) == 0
}

func controlOpening(tokens []string, open int) bool {
	start := open - 1
	for start >= 0 && tokens[start] != ";" && tokens[start] != "{" && tokens[start] != "}" {
		start--
	}
	if start+1 >= open {
		return false
	}
	return isControlKeyword(tokens[start+1])
}

func tokenSequenceSpans(needles, haystack []string) []tokenSeqRange {
	if len(needles) == 0 {
		return nil
	}
	var out []tokenSeqRange
	for start := range haystack {
		at := 0
		for at < len(needles) && start+at < len(haystack) && tokenTextsMatch(haystack[start+at], needles[at]) {
			at++
		}
		if at == len(needles) {
			out = append(out, tokenSeqRange{start: start, end: start + at})
		}
	}
	return out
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

func alignmentMatchScore(source, dest flatContentToken) int {
	if source.text == dest.text {
		if completeRawLiteral(source.text) {
			return 4
		}
		if hasMeaningfulToken([]string{source.text}) {
			return 3
		}
		return 1
	}
	if rawBoundaryAndLiteral(source.text, dest.text) || rawBoundaryAndLiteral(dest.text, source.text) {
		return 1
	}
	return 0
}

func completeRawLiteral(text string) bool {
	return len(text) >= 2 && strings.HasPrefix(text, "`") && strings.HasSuffix(text, "`")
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
	best := 0
	bestAt := -1
	for at := dest.start; at < dest.end; at++ {
		if score := alignmentMatchScore(a.source[sourceAt], a.dest[at]); score > best {
			best = score
			bestAt = at
		}
	}
	if bestAt >= 0 {
		a.pairs = append(a.pairs, [2]int{sourceAt, bestAt})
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
			best := max(previous[destAt], current[destAt-1])
			if score := alignmentMatchScore(source[sourceAt], dest[destStart+destAt-1]); score > 0 {
				best = max(best, previous[destAt-1]+score)
			}
			current[destAt] = best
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
			best := max(previous[destAt], current[destAt+1])
			if score := alignmentMatchScore(source[sourceAt], dest[destStart+destAt]); score > 0 {
				best = max(best, previous[destAt+1]+score)
			}
			current[destAt] = best
		}
		previous, current = current, previous
	}
	return previous, true
}

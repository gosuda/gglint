package finding

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/scanner"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	errOptionRevision  = errors.New("diff: revision must not start with '-'")
	errOutsideWorkTree = errors.New("outside the work tree")
)

// ResolveRevision pins the comparison tree before a run can edit any files.
func ResolveRevision(ctx context.Context, dir, rev string) (string, error) {
	if strings.HasPrefix(rev, "-") {
		return "", errOptionRevision
	}
	if _, err := workTree(ctx, dir); err != nil {
		return "", err
	}
	pinned, err := resolvePinned(ctx, dir, rev)
	if err != nil {
		return "", fmt.Errorf("diff: resolve %q: %w", rev, err)
	}
	return pinned, nil
}

func resolvePinned(ctx context.Context, dir, rev string) (string, error) {
	// Dots can be part of a revision selector. Prefer a complete object name
	// over range splitting, as Git does.
	if object, err := resolveObject(ctx, dir, rev); err == nil {
		tree, err := peelRevision(ctx, dir, object, "tree")
		if err != nil {
			return "", err
		}
		return pinnedTree(tree), nil
	}
	left, right, three, ranged := splitRange(rev)
	if !ranged {
		_, err := resolveObject(ctx, dir, rev)
		return "", err
	}
	leftEnd, err := resolveEndpoint(ctx, dir, left, three)
	if err != nil {
		return "", err
	}
	rightEnd, err := resolveEndpoint(ctx, dir, right, three)
	if err != nil {
		return "", err
	}
	if !three {
		return pinnedRange(leftEnd.tree, rightEnd.tree), nil
	}
	merged, err := gitOutput(ctx, dir, "merge-base", leftEnd.commit, rightEnd.commit)
	if err != nil {
		return "", err
	}
	tree, err := peelRevision(ctx, dir, strings.TrimSpace(string(merged)), "tree")
	if err != nil {
		return "", err
	}
	return pinnedTree(tree), nil
}

const (
	pinnedTreePrefix  = "gglint-pinned-tree:"
	pinnedRangePrefix = "gglint-pinned-range:"
)

func pinnedTree(tree string) string {
	return pinnedTreePrefix + tree
}

func pinnedRange(left, right string) string {
	return pinnedRangePrefix + left + ":" + right
}

func parsePinned(rev string) (tree, left, right string, ranged bool) {
	if value, ok := strings.CutPrefix(rev, pinnedTreePrefix); ok {
		return value, "", "", false
	}
	if value, ok := strings.CutPrefix(rev, pinnedRangePrefix); ok {
		left, right, ok = strings.Cut(value, ":")
		if ok {
			return "", left, right, true
		}
	}
	return rev, "", "", false
}

type endpointRevision struct {
	commit, tree string
}

func resolveEndpoint(ctx context.Context, dir, rev string, needCommit bool) (endpointRevision, error) {
	object, err := resolveObject(ctx, dir, revisionEndpoint(rev))
	if err != nil {
		return endpointRevision{}, err
	}
	if !needCommit {
		tree, treeErr := peelRevision(ctx, dir, object, "tree")
		if treeErr != nil {
			return endpointRevision{}, treeErr
		}
		return endpointRevision{tree: tree}, nil
	}
	commit, err := peelRevision(ctx, dir, object, "commit")
	if err != nil {
		return endpointRevision{}, err
	}
	tree, err := peelRevision(ctx, dir, commit, "tree")
	if err != nil {
		return endpointRevision{}, err
	}
	return endpointRevision{commit: commit, tree: tree}, nil
}

func splitRange(rev string) (left, right string, three, ok bool) {
	if before, after, found := strings.Cut(rev, "..."); found {
		return before, after, true, true
	}
	if before, after, found := strings.Cut(rev, ".."); found {
		return before, after, false, true
	}
	return "", "", false, false
}

func revisionEndpoint(rev string) string {
	if rev == "" {
		return "HEAD"
	}
	return rev
}

func resolveObject(ctx context.Context, dir, rev string) (string, error) {
	out, err := gitOutput(ctx, dir, "rev-parse", "--verify", "--end-of-options", rev)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func peelRevision(ctx context.Context, dir, rev, kind string) (string, error) {
	out, err := gitOutput(ctx, dir, "rev-parse", "--verify", "--end-of-options", rev+"^{"+kind+"}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func gitOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = withoutGitDiffOptions(os.Environ())
	data, err := cmd.Output()
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && len(exit.Stderr) != 0 {
			return nil, fmt.Errorf("git %s: %w: %s", args[0], err, bytes.TrimSpace(exit.Stderr))
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return data, nil
}

type hunk struct {
	start, count int
}

func withoutGitDiffOptions(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		return strings.HasPrefix(entry, "GIT_DIFF_OPTS=")
	})
}

func workTree(ctx context.Context, dir string) (string, error) {
	data, err := gitOutput(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("diff: %w", err)
	}
	return filepath.FromSlash(strings.TrimSuffix(string(data), "\n")), nil
}

func changedSince(ctx context.Context, fs []Finding, dir, rev string) ([]Finding, error) {
	if strings.HasPrefix(rev, "-") {
		return nil, errOptionRevision
	}
	root, err := workTree(ctx, dir)
	if err != nil {
		return nil, err
	}
	paths, err := changedPaths(ctx, root, rev)
	if err != nil {
		return nil, fmt.Errorf("diff: %w", err)
	}
	// Git reports a physical work tree. Keep the caller's spelling on
	// findings and resolve the invocation directory only for matching.
	physical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, fmt.Errorf("diff: resolve work directory: %w", err)
	}
	return filterChanges(fs, paths, root, physical)
}

func filterChanges(fs []Finding, paths changes, root, dir string) ([]Finding, error) {
	kept := fs[:0]
	for _, f := range fs {
		if f.Rule == TypecheckRule {
			kept = append(kept, f)
			continue
		}
		pos := f.Pos
		if f.PhysicalPos.Path != "" {
			pos = f.PhysicalPos
		}
		path, err := workTreePath(root, dir, pos.Path)
		if err != nil {
			if errors.Is(err, errOutsideWorkTree) {
				continue
			}
			return nil, err
		}
		if paths.contains(path, pos.Line) {
			kept = append(kept, f)
		}
	}
	return kept, nil
}

func workTreePath(root, dir, path string) (string, error) {
	name := filepath.FromSlash(path)
	if !filepath.IsAbs(name) {
		name = filepath.Join(dir, name)
	}
	rel, err := filepath.Rel(root, name)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("diff: %q is %w %q", path, errOutsideWorkTree, root)
	}
	return filepath.ToSlash(rel), nil
}

type changes map[string][]hunk

func (paths changes) contains(path string, line int) bool {
	hunks, ok := paths[path]
	if !ok || hunks == nil {
		return ok
	}
	return slices.ContainsFunc(hunks, func(h hunk) bool { return line >= h.start && line-h.start < h.count })
}

// Zero context makes each destination range exactly the added lines.
// A nil slice marks an untracked file, where all lines are new.
func changedPaths(ctx context.Context, root, rev string) (changes, error) {
	tree, left, right, ranged := parsePinned(rev)
	if ranged {
		exact, err := diffPatch(ctx, root, left, right)
		if err != nil {
			return nil, err
		}
		worktree, err := diffPatch(ctx, root, right)
		if err != nil {
			return nil, err
		}
		return exact.mapToWorktree(ctx, worktree, newLexicalContext(root, right)), nil
	}
	patch, err := diffPatch(ctx, root, tree)
	if err != nil {
		return nil, err
	}
	paths := patch.changed()
	untracked, err := gitOutput(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	for path := range bytes.SplitSeq(untracked, []byte{0}) {
		if len(path) > 0 {
			paths[string(path)] = nil
		}
	}
	return paths, nil
}

func diffPatch(ctx context.Context, root string, revisions ...string) (patchFiles, error) {
	args := []string{
		"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-relative",
		"--src-prefix=a/", "--dst-prefix=b/", "--unified=0", "--inter-hunk-context=0", "--find-renames",
	}
	args = append(args, revisions...)
	args = append(args, "--")
	patch, err := gitOutput(ctx, root, args...)
	if err != nil {
		return nil, err
	}
	return parsePatch(patch)
}

type diffHunk struct {
	sourceStart, sourceCount int
	destStart, destCount     int
	sourceLines, destLines   []string
}

type filePatch struct {
	source, dest string
	hunks        []diffHunk
}

type patchFiles map[string]filePatch

func (files patchFiles) changed() changes {
	paths := make(changes)
	for name, file := range files {
		for _, h := range file.hunks {
			if h.destCount > 0 {
				paths[name] = append(paths[name], hunk{h.destStart, h.destCount})
			}
		}
	}
	return paths
}

func (files patchFiles) mapToWorktree(ctx context.Context, worktree patchFiles, lexical *lexicalContext) changes {
	paths := make(changes)
	for name, file := range files {
		edit, ok := worktree[name]
		if !ok {
			edit = findRenameDestination(worktree, name)
		}
		mapped := mapSelectedLines(ctx, file.hunks, edit.hunks, lexical, edit)
		if len(mapped) != 0 {
			paths[edit.dest] = mergeHunks(mapped)
		}
	}
	return paths
}

func mapSelectedLines(ctx context.Context, selected, edits []diffHunk, lexical *lexicalContext, editFile filePatch) []hunk {
	var mapped []hunk
	for _, selectedHunk := range selected {
		if selectedHunk.destCount == 0 {
			continue
		}
		end := selectedHunk.destStart + selectedHunk.destCount
		for line := selectedHunk.destStart; line < end; line++ {
			if mappedLine, ok := mapEditedLine(ctx, line, edits, lexical, editFile); ok {
				mapped = append(mapped, mappedLine)
			}
		}
	}
	return mapped
}

func findRenameDestination(worktree patchFiles, source string) filePatch {
	for _, file := range worktree {
		if file.source == source {
			return file
		}
	}
	return filePatch{dest: source}
}

func mapEditedLine(ctx context.Context, line int, edits []diffHunk, lexical *lexicalContext, editFile filePatch) (hunk, bool) {
	shift := 0
	for _, edit := range edits {
		sourceEnd := edit.sourceStart + edit.sourceCount
		switch {
		case edit.sourceCount == 0:
			if line > edit.sourceStart {
				shift += edit.destCount
			}
		case line < edit.sourceStart:
			return hunk{line + shift, 1}, true
		case line < sourceEnd:
			offset := line - edit.sourceStart
			if edit.sourceCount > edit.destCount {
				return mapShortenedLine(ctx, edit, offset, lexical, editFile)
			}
			if offset >= edit.destCount {
				return hunk{}, false
			}
			return hunk{edit.destStart + offset, 1}, true
		default:
			shift += edit.destCount - edit.sourceCount
		}
	}
	return hunk{line + shift, 1}, true
}

type editMapping struct {
	edit    diffHunk
	lexical *lexicalContext
	file    filePatch
}

func mapShortenedLine(ctx context.Context, edit diffHunk, offset int, lexical *lexicalContext, editFile filePatch) (hunk, bool) {
	if edit.destCount == 0 || offset >= len(edit.sourceLines) {
		return hunk{}, false
	}
	needle := strings.TrimSpace(edit.sourceLines[offset])
	for i, dest := range edit.destLines {
		if i >= edit.destCount {
			break
		}
		if contentSurvives(ctx, needle, strings.TrimSpace(dest), editMapping{edit: edit, lexical: lexical, file: editFile}, offset, i) {
			return hunk{edit.destStart + i, 1}, true
		}
	}
	return hunk{}, false
}

func contentSurvives(ctx context.Context, source, dest string, mapping editMapping, sourceOffset, destOffset int) bool {
	if needle, rawOnly, ok := rawStringNeedle(ctx, mapping, sourceOffset); ok && rawOnly {
		return rawStringNeedleInDest(needle, mapping, destOffset)
	}
	needles := scanContentTokens(source)
	for len(needles) > 0 && (needles[len(needles)-1].text == "," || needles[len(needles)-1].text == ";") {
		needles = needles[:len(needles)-1]
	}
	if len(needles) == 0 {
		return false
	}
	haystack := scanContentTokens(dest)
	if tokenSequenceContained(nonCommentTokens(needles), nonCommentTokens(haystack)) && commentsSurvive(commentTokens(needles), commentTokens(haystack)) {
		return true
	}
	return rawStringContentSurvives(ctx, mapping, sourceOffset, destOffset)
}

type contentToken struct {
	text    string
	comment bool
}

func scanContentTokens(src string) []contentToken {
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	var scan scanner.Scanner
	scan.Init(file, []byte(src), nil, scanner.ScanComments)
	var tokens []contentToken
	for {
		_, tok, lit := scan.Scan()
		if tok == token.EOF {
			return tokens
		}
		if tok == token.ILLEGAL || (tok == token.SEMICOLON && lit == "\n") {
			continue
		}
		text := lit
		if text == "" {
			text = tok.String()
		}
		tokens = append(tokens, contentToken{text: text, comment: tok == token.COMMENT})
	}
}

func nonCommentTokens(tokens []contentToken) []string {
	out := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if !tok.comment {
			out = append(out, tok.text)
		}
	}
	return out
}

func commentTokens(tokens []contentToken) []string {
	out := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if tok.comment {
			out = append(out, tok.text)
		}
	}
	return out
}

func commentsSurvive(needles, haystack []string) bool {
	remaining := slices.Clone(haystack)
	for _, needle := range needles {
		at := slices.Index(remaining, needle)
		if at < 0 {
			return false
		}
		remaining = slices.Delete(remaining, at, at+1)
	}
	return true
}

func tokenSequenceContained(needles, haystack []string) bool {
	if len(needles) == 0 {
		return true
	}
	for start := range haystack {
		at := 0
		for at < len(needles) && start+at < len(haystack) && haystack[start+at] == needles[at] {
			at++
		}
		if at == len(needles) {
			return true
		}
	}
	return false
}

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
	return strings.Split(string(data), "\n")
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
	if !ok {
		return false
	}
	return rawStringNeedleInDest(needle, mapping, destOffset)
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

func mergeHunks(input []hunk) []hunk {
	slices.SortFunc(input, func(a, b hunk) int { return a.start - b.start })
	out := input[:0]
	for _, h := range input {
		if len(out) == 0 || h.start > out[len(out)-1].start+out[len(out)-1].count {
			out = append(out, h)
			continue
		}
		end := max(out[len(out)-1].start+out[len(out)-1].count, h.start+h.count)
		out[len(out)-1].count = end - out[len(out)-1].start
	}
	return out
}

func parsePatch(patch []byte) (patchFiles, error) {
	parser := patchParser{files: make(patchFiles)}
	for raw := range bytes.Lines(patch) {
		if err := parser.line(raw); err != nil {
			return nil, err
		}
	}
	parser.finish()
	return parser.files, nil
}

type patchParser struct {
	files   patchFiles
	current *filePatch
	header  bool
}

func (p *patchParser) line(raw []byte) error {
	if bytes.HasPrefix(raw, []byte("diff --git ")) {
		p.finishFile()
		p.current = &filePatch{}
		p.header = true
		return nil
	}
	if p.header {
		return p.headerLine(raw)
	}
	return p.hunkLine(raw)
}

func (p *patchParser) headerLine(raw []byte) error {
	if bytes.HasPrefix(raw, []byte("rename from ")) {
		return p.setPath(raw[len("rename from "):], "", &p.current.source)
	}
	if bytes.HasPrefix(raw, []byte("rename to ")) {
		return p.setPath(raw[len("rename to "):], "", &p.current.dest)
	}
	if bytes.HasPrefix(raw, []byte("--- ")) {
		return p.setPath(raw[4:], "a/", &p.current.source)
	}
	if !bytes.HasPrefix(raw, []byte("+++ ")) {
		return nil
	}
	if err := p.setPath(raw[4:], "b/", &p.current.dest); err != nil {
		return err
	}
	p.header = false
	return nil
}

func (p *patchParser) hunkLine(raw []byte) error {
	if p.current == nil || p.current.dest == "" {
		return nil
	}
	if !bytes.HasPrefix(raw, []byte("@@ ")) {
		p.recordHunkContent(raw)
		return nil
	}
	h, err := parseHunk(string(raw))
	if err != nil {
		return err
	}
	p.current.hunks = append(p.current.hunks, h)
	return nil
}

func (p *patchParser) recordHunkContent(raw []byte) {
	if len(p.current.hunks) == 0 || len(raw) < 2 {
		return
	}
	h := &p.current.hunks[len(p.current.hunks)-1]
	line := string(bytes.TrimSuffix(raw[1:], []byte("\n")))
	switch raw[0] {
	case '-':
		if len(h.sourceLines) < h.sourceCount {
			h.sourceLines = append(h.sourceLines, line)
		}
	case '+':
		if len(h.destLines) < h.destCount {
			h.destLines = append(h.destLines, line)
		}
	}
}

func (p *patchParser) setPath(raw []byte, prefix string, target *string) error {
	path, err := patchPath(string(bytes.TrimSuffix(raw, []byte("\n"))), prefix)
	if err != nil {
		return err
	}
	*target = path
	return nil
}

func (p *patchParser) finishFile() {
	if p.current != nil && p.current.dest != "" {
		p.files[p.current.dest] = *p.current
	}
}

func (p *patchParser) finish() {
	p.finishFile()
}

func patchPath(header, prefix string) (string, error) {
	path := strings.TrimSuffix(header, "\t")
	if strings.HasPrefix(path, "\"") {
		decoded, err := strconv.Unquote(path)
		if err != nil {
			return "", fmt.Errorf("decode git path %q: %w", path, err)
		}
		path = decoded
	}
	if path == "/dev/null" {
		return "", nil
	}
	name, ok := strings.CutPrefix(path, prefix)
	if !ok {
		return "", fmt.Errorf("invalid git path %q", path)
	}
	return name, nil
}

func parseHunk(header string) (diffHunk, error) {
	fields := strings.Fields(header)
	if len(fields) < 4 || fields[0] != "@@" {
		return diffHunk{}, fmt.Errorf("invalid git hunk %q", header)
	}
	sourceStart, sourceCount, err := hunkRange(fields[1], "-")
	if err != nil {
		return diffHunk{}, err
	}
	destStart, destCount, err := hunkRange(fields[2], "+")
	if err != nil {
		return diffHunk{}, err
	}
	return diffHunk{sourceStart: sourceStart, sourceCount: sourceCount, destStart: destStart, destCount: destCount}, nil
}

func hunkRange(field, prefix string) (start, count int, err error) {
	span, ok := strings.CutPrefix(field, prefix)
	if !ok {
		return 0, 0, fmt.Errorf("invalid git hunk range %q", field)
	}
	line, size, hasSize := strings.Cut(span, ",")
	start, err = strconv.Atoi(line)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid git hunk start: %w", err)
	}
	count = 1
	if hasSize {
		count, err = strconv.Atoi(size)
		if err != nil {
			return 0, 0, fmt.Errorf("invalid git hunk size: %w", err)
		}
	}
	return start, count, nil
}

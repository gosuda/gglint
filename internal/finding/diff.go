package finding

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
		return peelRevision(ctx, dir, object, "tree")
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
		// The analyzed files are the work-tree descendants of the left tree.
		// Diffing that tree against the work tree keeps the range's added or
		// edited lines in post-fix coordinates instead of using line numbers
		// from the committed right-hand snapshot.
		return leftEnd.tree, nil
	}
	merged, err := gitOutput(ctx, dir, "merge-base", leftEnd.commit, rightEnd.commit)
	if err != nil {
		return "", err
	}
	return peelRevision(ctx, dir, strings.TrimSpace(string(merged)), "tree")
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
	patch, err := gitOutput(ctx, root, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-relative",
		"--src-prefix=a/", "--dst-prefix=b/", "--unified=0", "--inter-hunk-context=0", "--find-renames", rev, "--")
	if err != nil {
		return nil, err
	}
	paths, err := parsePatch(patch)
	if err != nil {
		return nil, err
	}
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

func parsePatch(patch []byte) (changes, error) {
	paths := make(changes)
	var name string
	var inHeader bool
	for raw := range bytes.Lines(patch) {
		switch {
		case bytes.HasPrefix(raw, []byte("diff --git ")):
			name, inHeader = "", true
		case inHeader && bytes.HasPrefix(raw, []byte("+++ ")):
			dst, err := destination(string(bytes.TrimSuffix(raw[4:], []byte("\n"))))
			if err != nil {
				return nil, err
			}
			name, inHeader = dst, false
		case name != "" && bytes.HasPrefix(raw, []byte("@@ ")):
			if err := paths.addHunk(name, string(raw)); err != nil {
				return nil, err
			}
		}
	}
	return paths, nil
}

func (paths changes) addHunk(name, header string) error {
	h, err := destinationHunk(header)
	if err != nil {
		return err
	}
	if h.count > 0 {
		paths[name] = append(paths[name], h)
	}
	return nil
}

func destination(header string) (string, error) {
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
	name, ok := strings.CutPrefix(path, "b/")
	if !ok {
		return "", fmt.Errorf("invalid git destination %q", path)
	}
	return name, nil
}

func destinationHunk(header string) (hunk, error) {
	_, tail, _ := strings.Cut(header, " +")
	span, _, _ := strings.Cut(tail, " ")
	line, size, hasSize := strings.Cut(span, ",")
	start, err := strconv.Atoi(line)
	if err != nil {
		return hunk{}, fmt.Errorf("invalid git hunk start: %w", err)
	}
	count := 1
	if hasSize {
		count, err = strconv.Atoi(size)
		if err != nil {
			return hunk{}, fmt.Errorf("invalid git hunk size: %w", err)
		}
	}
	return hunk{start, count}, nil
}

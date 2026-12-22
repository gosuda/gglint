package finding

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

var errOptionRevision = errors.New("diff: revision must not start with '-'")

// ResolveRevision pins a single tree before a run can edit any files.
func ResolveRevision(ctx context.Context, dir, rev string) (string, error) {
	if strings.HasPrefix(rev, "-") {
		return "", errOptionRevision
	}
	if _, err := workTree(ctx, dir); err != nil {
		return "", err
	}
	out, err := gitOutput(ctx, dir, "rev-parse", "--verify", "--end-of-options", rev+"^{tree}")
	if err != nil {
		return "", fmt.Errorf("diff: resolve %q: %w", rev, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func gitOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // the executable is constant, caller-owned revisions reject a leading dash, and path operands follow --
	cmd.Dir = dir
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
		path, err := workTreePath(root, dir, f.Pos.Path)
		if err != nil {
			return nil, err
		}
		if paths.contains(path, f.Pos.Line) {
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
		return "", fmt.Errorf("diff: %q is outside the work tree %q", path, root)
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

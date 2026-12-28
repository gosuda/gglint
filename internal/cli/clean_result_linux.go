package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/gosuda/gglint/internal/driver"
	"github.com/gosuda/gglint/internal/finding"
)

func (s *session) cleanKey(ctx context.Context, inv driver.Invocation) ([sha256.Size]byte, error) {
	if s.opts.fix || s.opts.newFromRev != "" || len(inv.Patterns) != 1 || inv.Patterns[0] != "./..." {
		return [sha256.Size]byte{}, errUnverified
	}
	if !eligibleRoot(inv) {
		return [sha256.Size]byte{}, errUnverified
	}
	return fingerprint(ctx, inv)
}

func (s *session) vet(ctx context.Context, inv driver.Invocation) ([]finding.Finding, error) {
	key, err := s.cleanKey(ctx, inv)
	if err != nil {
		findings, _, vetErr := driver.Vet(ctx, inv)
		return findings, vetErr
	}
	dir := filepath.Dir(inv.ConfigFile)
	path := filepath.Join(dir, fmt.Sprintf("clean-%x", sha256.Sum256([]byte(inv.WorkDir))))
	if matchesClean(ctx, path, key) {
		return nil, ctx.Err()
	}
	findings, clean, err := driver.Vet(ctx, inv)
	if err != nil {
		return nil, err
	}
	if clean && canStoreClean(ctx, inv, key) {
		s.saveClean = func() error {
			return replaceFile(dir, path, key[:])
		}
	}
	return findings, ctx.Err()
}

func canStoreClean(ctx context.Context, inv driver.Invocation, key [sha256.Size]byte) bool {
	if ctx.Err() != nil || !coveredPackages(ctx, inv) {
		return false
	}
	after, err := fingerprint(ctx, inv)
	return err == nil && after == key && ctx.Err() == nil && eligibleRoot(inv)
}

func privateCache(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int64(stat.Uid) == int64(os.Geteuid()) && info.Mode().Perm()&0o022 == 0
}

func eligibleRoot(inv driver.Invocation) bool {
	info, err := os.Lstat(filepath.Join(inv.WorkDir, "go.mod"))
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if _, vendorErr := os.Lstat(filepath.Join(inv.WorkDir, "vendor")); !errors.Is(vendorErr, os.ErrNotExist) {
		return false
	}
	return outsideModule(inv.WorkDir, filepath.Dir(inv.ConfigFile))
}

func outsideModule(wd, cacheDir string) bool {
	workDir, err := filepath.EvalSymlinks(wd)
	if err != nil {
		return false
	}
	resolvedCacheDir, err := filepath.EvalSymlinks(cacheDir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(workDir, resolvedCacheDir)
	if err != nil || filepath.IsLocal(rel) {
		return false
	}
	info, err := os.Lstat(cacheDir)
	return err == nil && info.IsDir() && privateCache(info)
}

func matchesClean(ctx context.Context, path string, key [sha256.Size]byte) bool {
	if ctx.Err() != nil {
		return false
	}
	file, err := os.OpenFile(filepath.Clean(path), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() != sha256.Size || !privateCache(info) {
		return false
	}
	var got [sha256.Size]byte
	_, err = io.ReadFull(file, got[:])
	return err == nil && got == key
}

func coveredPackages(ctx context.Context, inv driver.Invocation) bool {
	const coverage = `{{if or .CgoFiles .SwigFiles .SwigCXXFiles}}unsupported{{else if and .Module .Module.Main}}{{if or .SFiles .EmbedPatterns .TestEmbedPatterns .XTestEmbedPatterns}}unsupported{{else}}{{.Dir}}{{end}}{{else if and .Module .SFiles}}unsupported{{end}}`
	cmd := exec.CommandContext(ctx, "go", "list", "-deps", "-test", "-mod=readonly", "-f", coverage)
	if len(inv.BuildTags) != 0 {
		cmd.Args = append(cmd.Args, "-tags="+strings.Join(inv.BuildTags, ","))
	}
	cmd.Args = append(cmd.Args, "./...")
	cmd.Dir = inv.WorkDir
	cmd.Env = append(cmd.Environ(), "GOPROXY=off", "GONOPROXY=none")
	out, err := cmd.Output()
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		return false
	}
	return coveredDirs(inv.WorkDir, out)
}

func coveredDirs(wd string, out []byte) bool {
	for line := range strings.Lines(string(out)) {
		dir := strings.TrimSuffix(line, "\n")
		if dir == "" {
			continue
		}
		rel, err := filepath.Rel(wd, dir)
		if err != nil || !filepath.IsLocal(rel) || ignoredPackagePath(rel) {
			return false
		}
	}
	return true
}

func ignoredPackagePath(rel string) bool {
	if rel == "." {
		return false
	}
	for part := range strings.SplitSeq(rel, "/") {
		if ignoredPackageDir(part) {
			return true
		}
	}
	return false
}

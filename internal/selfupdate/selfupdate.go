// Package selfupdate replaces the running gglint binary with the latest
// GitHub release archive for the current platform.
package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/mod/semver"
)

// Repo is the GitHub repository that publishes gglint releases.
const Repo = "https://github.com/gosuda/gglint"

// maxArchive caps every download; a release archive is well under it.
const maxArchive = 256 << 20

var (
	releaseTag   = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
	commitDigest = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Config names the release source and the binary to replace.
type Config struct {
	Repo    string // repository URL serving /releases/latest and /releases/download
	Current string // module version of the running binary, or "(devel)"
	Exe     string // path of the binary to replace
	GOOS    string
	GOARCH  string
	Client  *http.Client
	// Verify binds the archive and its signer to the release tag's commit on main.
	Verify func(ctx context.Context, archive, tag string) error
}

// Attested verifies the archive against the selected tag's commit on main.
func Attested(ctx context.Context, archive, tag string) error {
	digest, err := releaseCommit(ctx, tag)
	if err != nil {
		return err
	}
	repo := strings.TrimPrefix(Repo, "https://github.com/")
	cmd := exec.CommandContext(ctx, "gh", "attestation", "verify", archive,
		"--hostname", "github.com", "--repo", repo,
		"--signer-workflow", repo+"/.github/workflows/release.yml",
		"--signer-digest", digest, "--source-digest", digest)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("verify provenance with the GitHub CLI (gh attestation verify): %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

func releaseCommit(ctx context.Context, tag string) (string, error) {
	if !releaseTag.MatchString(tag) {
		return "", errors.New("invalid release tag")
	}
	repo := strings.TrimPrefix(Repo, "https://github.com/")
	endpoint := "repos/" + repo + "/compare/refs%2Ftags%2F" + tag + "...refs%2Fheads%2Fmain"
	cmd := exec.CommandContext(ctx, "gh", "api", "--hostname", "github.com", endpoint,
		"--jq", `if .status == "ahead" or .status == "identical" then .base_commit.sha else error("release tag is not on main") end`)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("authorize release commit with the GitHub CLI: %w", err)
	}
	digest := strings.TrimSpace(string(out))
	if !commitDigest.MatchString(digest) {
		return "", errors.New("GitHub returned an invalid release commit")
	}
	return digest, nil
}

// Result reports what Update did.
type Result struct {
	From, To string
	Updated  bool
}

// Update installs the latest release over cfg.Exe unless the running version
// is already at or past it. A build without a semver version always updates.
func Update(ctx context.Context, cfg Config) (Result, error) {
	target, err := inspect(cfg.Exe)
	if err != nil {
		return Result{}, err
	}
	tag, err := latestTag(ctx, cfg)
	if err != nil {
		return Result{}, err
	}
	res := Result{From: cfg.Current, To: tag}
	if semver.IsValid(cfg.Current) && semver.Compare(cfg.Current, tag) >= 0 {
		return res, nil
	}
	bin, err := download(ctx, cfg, tag)
	if err != nil {
		return res, err
	}
	if err := target.replace(ctx, bin); err != nil {
		return res, err
	}
	res.Updated = true
	return res, nil
}

// download fetches the release archive for cfg's platform, verifies its
// provenance, and returns the gglint binary inside it.
func download(ctx context.Context, cfg Config, tag string) ([]byte, error) {
	name := fmt.Sprintf("gglint-%s-%s-%s", tag, cfg.GOOS, cfg.GOARCH)
	base := cfg.Repo + "/releases/download/" + tag + "/"
	asset, extract := name+".tar.gz", fromTarGz(name+"/gglint")
	if cfg.GOOS == "windows" {
		asset, extract = name+".zip", fromZip(name+"/gglint.exe")
	}
	archive, err := fetch(ctx, cfg.Client, base+asset)
	if err != nil {
		return nil, err
	}
	if verr := cfg.verify(ctx, archive, asset, tag); verr != nil {
		return nil, verr
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	bin, err := extract(archive)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", asset, err)
	}
	return bin, nil
}

// latestTag reads the tag from the redirect of /releases/latest, which needs no
// API token and has no API rate limit.
func latestTag(ctx context.Context, cfg Config) (string, error) {
	client := *cfg.Client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	url := cfg.Repo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("resolve latest release: %w", err)
	}
	defer resp.Body.Close()
	loc := resp.Header.Get("Location")
	if resp.StatusCode/100 != 3 || loc == "" {
		return "", fmt.Errorf("resolve latest release: %s answered %s without a redirect", url, resp.Status)
	}
	tag := path.Base(loc)
	if !releaseTag.MatchString(tag) {
		return "", fmt.Errorf("resolve latest release: redirect %q names no vMAJOR.MINOR.PATCH tag", loc)
	}
	return tag, nil
}

func fetch(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxArchive+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	if len(data) > maxArchive {
		return nil, fmt.Errorf("download %s: larger than %d bytes", url, maxArchive)
	}
	return data, nil
}

// verify writes archive to a private temporary file for the verifier.
func (cfg Config) verify(ctx context.Context, archive []byte, asset, tag string) error {
	dir, err := os.MkdirTemp("", "gglint-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, asset)
	if err := os.WriteFile(file, archive, 0o600); err != nil {
		return err
	}
	if err := cfg.Verify(ctx, file, tag); err != nil {
		return fmt.Errorf("%s: %w", asset, err)
	}
	return nil
}

func fromZip(member string) func([]byte) ([]byte, error) {
	return func(archive []byte) ([]byte, error) {
		zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, err
		}
		f, err := zr.Open(member)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return readCapped(f)
	}
}

func fromTarGz(member string) func([]byte) ([]byte, error) {
	return func(archive []byte) ([]byte, error) {
		gz, err := gzip.NewReader(bytes.NewReader(archive))
		if err != nil {
			return nil, err
		}
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				return nil, fmt.Errorf("archive has no %s", member)
			}
			if err != nil {
				return nil, err
			}
			if hdr.Name == member && hdr.Typeflag == tar.TypeReg {
				return readCapped(tr)
			}
		}
	}
}

func readCapped(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxArchive+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxArchive {
		return nil, fmt.Errorf("binary larger than %d bytes", maxArchive)
	}
	return data, nil
}

type installation struct {
	name, path string
	info       os.FileInfo
}

func inspect(name string) (installation, error) {
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil {
		return installation{}, err
	}
	// Stat the open handle. On Windows a path-based Stat can fetch the
	// file ID lazily, after a competing update replaced the file.
	f, err := os.Open(resolved)
	if err != nil {
		return installation{}, err
	}
	info, err := f.Stat()
	if closeErr := errors.Join(err, f.Close()); closeErr != nil {
		return installation{}, closeErr
	}
	return installation{name, resolved, info}, nil
}

func (old installation) replace(ctx context.Context, bin []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(old.path), ".gglint-update-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(bin)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr, os.Chmod(tmp.Name(), old.info.Mode().Perm())); err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	if err := old.commit(ctx, tmp.Name()); err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	return nil
}

// Serialize only the identity check and swap. A competing process may
// download in parallel, but it cannot commit against a stale snapshot.
func (old installation) commit(ctx context.Context, next string) error {
	lock := old.path + ".update.lock"
	if err := os.Mkdir(lock, 0o700); err != nil {
		return fmt.Errorf("lock installation: %w", err)
	}
	defer os.Remove(lock)
	current, err := inspect(old.name)
	if err != nil {
		return err
	}
	if current.path != old.path || !os.SameFile(current.info, old.info) ||
		current.info.Size() != old.info.Size() || !current.info.ModTime().Equal(old.info.ModTime()) {
		return fmt.Errorf("%s changed during update", old.name)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return swap(next, old.path)
}

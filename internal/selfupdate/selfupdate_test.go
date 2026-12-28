package selfupdate_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gosuda/gglint/internal/selfupdate"
)

const latest = "v9.9.9"

// release serves the GitHub release URL shapes for one tag.
func release(t *testing.T, goos string) *httptest.Server {
	t.Helper()
	return releaseWith(t, goos, "amd64", latest, "new binary")
}

func releaseWith(t *testing.T, goos, arch, tag, body string) *httptest.Server {
	t.Helper()
	name := fmt.Sprintf("gglint-%s-%s-%s", tag, goos, arch)
	var asset string
	var archive []byte
	if goos == "windows" {
		asset, archive = name+".zip", zipped(t, name+"/gglint.exe", body)
	} else {
		asset, archive = name+".tar.gz", tarGz(t, name+"/gglint", body)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/tag/"+tag, http.StatusFound)
	})
	download := "GET /releases/download/" + tag + "/" + asset
	mux.HandleFunc(download, func(w http.ResponseWriter, _ *http.Request) {
		if _, err := w.Write(archive); err != nil {
			t.Error(err)
		}
	})
	mux.HandleFunc(download+".sha256", func(w http.ResponseWriter, _ *http.Request) {
		if _, err := fmt.Fprintf(w, "%x  %s\n", sha256.Sum256(archive), asset); err != nil {
			t.Error(err)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func tarGz(t *testing.T, name, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipped(t *testing.T, name, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func accept(context.Context, string, string) error { return nil }

func run(t *testing.T, srv *httptest.Server, goos, current string, verify func(context.Context, string, string) error) (selfupdate.Result, string, error) {
	t.Helper()
	cfg := updateConfig(t, srv)
	cfg.GOOS, cfg.Current, cfg.Verify = goos, current, verify
	res, err := selfupdate.Update(t.Context(), cfg)
	return res, installed(t, cfg.Exe), err
}

func updateConfig(t *testing.T, srv *httptest.Server) selfupdate.Config {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "gglint")
	if err := os.WriteFile(exe, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return selfupdate.Config{
		Repo: srv.URL, Current: "v0.1.0", Exe: exe, GOOS: "linux", GOARCH: "amd64", Client: srv.Client(), Verify: accept,
	}
}

func installed(t *testing.T, exe string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(exe))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "gglint" && entry.Name() != "gglint.old" {
			t.Fatalf("left an update file %s", entry.Name())
		}
	}
	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

func TestUpdate_canceledAtVerification(t *testing.T) {
	t.Parallel()
	cfg := updateConfig(t, release(t, "linux"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg.Verify = func(context.Context, string, string) error {
		cancel()
		return nil
	}
	res, err := selfupdate.Update(ctx, cfg)
	if got := installed(t, cfg.Exe); !errors.Is(err, context.Canceled) || res.Updated || got != "old binary" {
		t.Fatalf("result %+v, binary %q, err %v", res, got, err)
	}
}

func TestUpdate_preservesNewerInstallation(t *testing.T) {
	t.Parallel()
	newer := updateConfig(t, release(t, "linux"))
	older := newer
	srv := releaseWith(t, older.GOOS, older.GOARCH, "v1.0.0", "stale binary")
	older.Repo, older.Client = srv.URL, srv.Client()
	// The newer invocation completes while the older download is verified.
	older.Verify = func(ctx context.Context, _, _ string) error {
		if res, err := selfupdate.Update(ctx, newer); err != nil || !res.Updated {
			t.Fatalf("competing update: %+v, %v", res, err)
		}
		return nil
	}
	res, err := selfupdate.Update(t.Context(), older)
	if got := installed(t, older.Exe); err == nil || res.Updated || got != "new binary" {
		t.Fatalf("result %+v, binary %q, err %v", res, got, err)
	}
}

func TestUpdate_simultaneousOlderCannotDowngradeNewerInstallation(t *testing.T) {
	t.Parallel()
	newer := updateConfig(t, release(t, "linux"))
	older := newer
	srv := releaseWith(t, older.GOOS, older.GOARCH, "v1.0.0", "stale binary")
	older.Repo, older.Client = srv.URL, srv.Client()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	olderEntered := make(chan struct{}, 1)
	newerEntered := make(chan struct{}, 1)
	releaseOlder := make(chan struct{})
	releaseNewer := make(chan struct{})
	older.Verify = func(ctx context.Context, _, _ string) error {
		olderEntered <- struct{}{}
		select {
		case <-releaseOlder:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	newer.Verify = func(ctx context.Context, _, _ string) error {
		newerEntered <- struct{}{}
		select {
		case <-releaseNewer:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	type outcome struct {
		res selfupdate.Result
		err error
	}
	olderDone := make(chan outcome, 1)
	newerDone := make(chan outcome, 1)
	go func() {
		res, err := selfupdate.Update(ctx, older)
		olderDone <- outcome{res, err}
	}()
	go func() {
		res, err := selfupdate.Update(ctx, newer)
		newerDone <- outcome{res, err}
	}()
	for _, entered := range []chan struct{}{olderEntered, newerEntered} {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatalf("an update did not reach verification while the other was running: %v", ctx.Err())
		}
	}
	close(releaseNewer)
	var newerOutcome outcome
	select {
	case newerOutcome = <-newerDone:
	case <-ctx.Done():
		t.Fatalf("newer update did not finish after release: %v", ctx.Err())
	}
	if newerOutcome.err != nil || !newerOutcome.res.Updated {
		t.Fatalf("newer update: %+v, %v; want an installed update", newerOutcome.res, newerOutcome.err)
	}
	if got := installed(t, older.Exe); got != "new binary" {
		t.Fatalf("binary before the older update finished is %q, want the newer %q", got, "new binary")
	}
	close(releaseOlder)
	var olderOutcome outcome
	select {
	case olderOutcome = <-olderDone:
	case <-ctx.Done():
		t.Fatalf("older update did not finish after release: %v", ctx.Err())
	}
	if olderOutcome.err == nil || olderOutcome.res.Updated {
		t.Fatalf("older update: %+v, %v; want refusal after the newer installation", olderOutcome.res, olderOutcome.err)
	}
	if got := installed(t, older.Exe); got != "new binary" {
		t.Fatalf("binary after the older update finished is %q, want the newer %q, not the stale %q", got, "new binary", "stale binary")
	}
}

func TestUpdate_stalledRequestHonorsDeadline(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	cfg := updateConfig(t, srv)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	res, err := selfupdate.Update(ctx, cfg)
	if got := installed(t, cfg.Exe); !errors.Is(err, context.DeadlineExceeded) || res.Updated || got != "old binary" {
		t.Fatalf("result %+v, binary %q, err %v", res, got, err)
	}
}

func TestUpdate_replacesOlderBinaryFromEachArchiveLayout(t *testing.T) {
	t.Parallel()
	for _, goos := range []string{"linux", "windows"} {
		t.Run(goos, func(t *testing.T) {
			t.Parallel()
			res, got, err := run(t, release(t, goos), goos, "v0.1.0", accept)
			if err != nil || !res.Updated || res.To != latest || got != "new binary" {
				t.Fatalf("res %+v, binary %q, err %v; want updated to %s with the archived binary", res, got, err, latest)
			}
		})
	}
}

func TestUpdate_keepsBinaryAtOrPastLatest(t *testing.T) {
	t.Parallel()
	for _, current := range []string{latest, "v10.0.0", "v9.9.10-0.20261208000000-abcdef123456"} {
		res, got, err := run(t, release(t, "linux"), "linux", current, accept)
		if err != nil || res.Updated || got != "old binary" {
			t.Errorf("current %s: res %+v, binary %q, err %v; want no change", current, res, got, err)
		}
	}
}

func TestUpdate_refusesUnattestedArchive(t *testing.T) {
	t.Parallel()
	reject := func(context.Context, string, string) error { return errors.New("no attestation") }
	res, got, err := run(t, release(t, "linux"), "linux", "(devel)", reject)
	if err == nil || res.Updated || got != "old binary" {
		t.Fatalf("res %+v, binary %q, err %v; want an error and the old binary", res, got, err)
	}
}

package selfupdate_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/gglint/internal/selfupdate"
)

const latest = "v9.9.9"

// release serves the GitHub release URL shapes for one tag.
func release(t *testing.T, goos string) *httptest.Server {
	t.Helper()
	name := fmt.Sprintf("gglint-%s-%s-amd64", latest, goos)
	asset, archive := name+".tar.gz", tarGz(t, name+"/gglint", "new binary")
	if goos == "windows" {
		asset, archive = name+".zip", zipped(t, name+"/gglint.exe", "new binary")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/tag/"+latest, http.StatusFound)
	})
	mux.HandleFunc("GET /releases/download/"+latest+"/"+asset, func(w http.ResponseWriter, _ *http.Request) {
		if _, err := w.Write(archive); err != nil {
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
	exe := filepath.Join(t.TempDir(), "gglint")
	if err := os.WriteFile(exe, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := selfupdate.Update(t.Context(), selfupdate.Config{
		Repo: srv.URL, Current: current, Exe: exe, GOOS: goos, GOARCH: "amd64", Client: srv.Client(), Verify: verify,
	})
	got, rerr := os.ReadFile(exe)
	if rerr != nil {
		t.Fatal(rerr)
	}
	return res, string(got), err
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

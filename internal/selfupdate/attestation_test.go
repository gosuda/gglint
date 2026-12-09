package selfupdate_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/gosuda/gglint/internal/selfupdate"
)

const attestationCLI = `#!/bin/sh
set -eu
dir=${0%/*}
case "$1" in
api)
    printf 'reached\n' >"$dir/api-reached"
    query=
    endpoint=
    shift
    while [ "$#" -gt 0 ]; do
        case "$1" in
        --hostname) [ "$2" = github.com ]; shift 2 ;;
        --jq) query=$2; shift 2 ;;
        *) endpoint=$1; shift ;;
        esac
    done
    [ "$endpoint" = 'repos/gosuda/gglint/compare/refs%2Ftags%2Fv9.9.9...refs%2Fheads%2Fmain' ]
    [ ! -f "$dir/api-error" ]
    jq -er "$query" "$dir/comparison.json"
    ;;
attestation)
    printf 'reached\n' >"$dir/verification-reached"
    [ "$2" = verify ]
    [ -s "$3" ]
    shift 3
    while [ "$#" -gt 0 ]; do
        case "$1" in
        --hostname) [ "$2" = github.com ] ;;
        --repo) [ "$2" = gosuda/gglint ] ;;
        --signer-workflow) [ "$2" = gosuda/gglint/.github/workflows/release.yml ] ;;
        --signer-digest) [ "$2" = "$(cat "$dir/signer")" ] ;;
        --source-digest) [ "$2" = "$(cat "$dir/source")" ] ;;
        *) exit 2 ;;
        esac
        shift 2
    done
    ;;
*) exit 2 ;;
esac
`

func TestUpdate_authorizesReleaseCommit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the GitHub CLI protocol fixture needs a POSIX shell")
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Fatal("the GitHub CLI protocol fixture requires jq to evaluate the actual authorization expression")
	}
	t.Setenv("PATH", os.Getenv("PATH"))
	const authorized = "0123456789abcdef0123456789abcdef01234567"
	const other = "89abcdef0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name, status, digest, signer, source string
		apiError, wantUpdate, wantVerify     bool
	}{
		{name: "main tip", status: "identical", digest: authorized, signer: authorized, source: authorized, wantUpdate: true, wantVerify: true},
		{name: "main ancestor", status: "ahead", digest: authorized, signer: authorized, source: authorized, wantUpdate: true, wantVerify: true},
		{name: "unmerged descendant", status: "behind", digest: authorized, signer: authorized, source: authorized},
		{name: "unmerged branch", status: "diverged", digest: authorized, signer: authorized, source: authorized},
		{name: "unknown ancestry", digest: authorized, signer: authorized, source: authorized},
		{name: "missing commit", status: "ahead"},
		{name: "short commit", status: "ahead", digest: "0123456"},
		{name: "nonhex commit", status: "ahead", digest: "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"},
		{name: "API failure", status: "ahead", digest: authorized, apiError: true},
		{name: "different signer revision", status: "ahead", digest: authorized, signer: other, source: authorized, wantVerify: true},
		{name: "different source revision", status: "ahead", digest: authorized, signer: authorized, source: other, wantVerify: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			comparison, err := json.Marshal(struct {
				Status string            `json:"status"`
				Base   map[string]string `json:"base_commit"`
			}{Status: tc.status, Base: map[string]string{"sha": tc.digest}})
			if err != nil {
				t.Fatal(err)
			}
			files := map[string]string{"gh": attestationCLI, "comparison.json": string(comparison), "signer": tc.signer, "source": tc.source}
			if tc.apiError {
				files["api-error"] = "unavailable"
			}
			for name, content := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			res, binary, updateErr := run(t, release(t, "linux"), "linux", "(devel)", selfupdate.Attested)
			if _, err := os.Stat(filepath.Join(dir, "api-reached")); err != nil {
				t.Fatalf("authorization was not reached: %v; update error: %v", err, updateErr)
			}
			_, verifyErr := os.Stat(filepath.Join(dir, "verification-reached"))
			if (verifyErr == nil) != tc.wantVerify {
				t.Fatalf("verification reached = %v, want %v; update error: %v", verifyErr == nil, tc.wantVerify, updateErr)
			}
			wantBinary := "old binary"
			if tc.wantUpdate {
				wantBinary = "new binary"
			}
			if (updateErr == nil) != tc.wantUpdate || res.Updated != tc.wantUpdate || binary != wantBinary {
				t.Fatalf("updated=%v, binary=%q, err=%v; want updated=%v, binary=%q", res.Updated, binary, updateErr, tc.wantUpdate, wantBinary)
			}
		})
	}
}

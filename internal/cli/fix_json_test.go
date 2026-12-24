package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/gosuda/gglint/internal/config"
)

func TestFixRejectsStagedSiblingOnJSONAnalyzerError(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the controlled Go wrapper requires a POSIX shell")
	}
	toml := onlyRulesConfig(t, config.Standard, "gofumpt")
	dir := workspace(t, toml)
	path := filepath.Join(dir, "i", "i.go")
	before := readFile(t, path)
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	// Let the real vettool stage the edit to i.go, then append a report
	// from a unit that stayed in JSON mode.
	const script = `#!/bin/sh
for arg do
  case "$arg" in
    -fix-output=*)
      "$GGLINT_TEST_GO" "$@" || exit $?
      printf '%s\n' '{"m/z":{"nilness":{"error":"boom"}}}'
      exit 0 ;;
  esac
done
exec "$GGLINT_TEST_GO" "$@"
`
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	env := append(childEnv(t, dir),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GGLINT_TEST_GO="+realGo,
	)
	got := gglintEnv(t, dir, env, "run", "-fix", "./i", "./b")
	assertResult(t, got, result{code: 3, stderr: configLine(toml) + "gglint: internal: m/z: nilness: boom\n"})
	if after := readFile(t, path); after != before {
		t.Fatalf("staged sibling changed to %q, want %q", after, before)
	}
}

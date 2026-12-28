package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func cleanModule(t *testing.T) (dir string, run func(...string) result, vetCount func() int) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the vet counter uses a POSIX shell and Linux file identities")
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	dir, bin := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/clean\n\ngo 1.27\n")
	writeFile(t, filepath.Join(dir, "p.go"), "package p\n\n// Count records the items we receive.\nconst Count = 1\n")
	wrapper := filepath.Join(bin, "go")
	writeFile(t, wrapper, `#!/bin/sh
set -eu
if [ "$1" = vet ]; then printf 'v' >> "$VET_LOG"; fi
if [ "$1" = list ] && [ "${2-}" = -deps ] && [ -f .interrupt-coverage ]; then kill -INT "$PPID"; fi
if [ "$1" = env ] && [ "${2-}" = -json ] && [ -f .go-env.json ]; then exec cat .go-env.json; fi
exec "$GO_TOOL" "$@"
`)
	if err := os.Chmod(wrapper, 0o750); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(bin, "calls")
	writeFile(t, log, "")
	env := append(childEnv(t, dir), "GOENV=off", "GOFLAGS=", "GOCACHEPROG=", "GO_TOOL="+goTool, "VET_LOG="+log,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "XDG_CACHE_HOME="+t.TempDir(), "GOCACHE="+filepath.Join(t.TempDir(), "go"))
	run = func(args ...string) result { return gglintEnv(t, dir, env, args...) }
	return dir, run, func() int { return len(readFile(t, log)) }
}

func TestCleanResultReusesOnlyCleanReports(t *testing.T) {
	t.Parallel()
	dir, run, calls := cleanModule(t)
	cold := run("run")
	assertResult(t, cold, result{stdout: "gglint: 0 findings in 0 files (mode standard)\n"})
	if n := calls(); n != 1 {
		t.Fatalf("cold scan ran vet %d times", n)
	}
	assertResult(t, run("run", "./..."), cold)
	json := run("run", "-format", "json")
	if json.code != 0 || json.stderr != "" || !strings.Contains(json.stdout, `"findings":[]`) {
		t.Fatalf("clean JSON: %+v", json)
	}
	if n := calls(); n != 1 {
		t.Fatalf("two unchanged scans started %d extra vet commands", n-1)
	}
	path := filepath.Join(dir, "p.go")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	const typo = "rec" + "ieve"
	writeFile(t, path, strings.Replace(readFile(t, path), "receive", typo, 1))
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	dirty := run("run")
	if dirty.code != 1 || !strings.Contains(dirty.stdout, typo) || !strings.Contains(dirty.stdout, "[misspell]") {
		t.Fatalf("same-size edit with restored timestamp: %+v", dirty)
	}
	assertResult(t, run("run"), dirty)
	if n := calls(); n != 3 {
		t.Fatalf("both dirty scans must run vet: %d total calls", n)
	}
}

func TestCleanResultTracksPackageMembership(t *testing.T) {
	t.Parallel()
	dir, run, calls := cleanModule(t)
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sub, "q.go")
	writeFile(t, file, "package sub\n\nconst Q = 1\n")
	cold := run("run")
	if cold.code != 0 {
		t.Fatalf("cold: %+v", cold)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	assertResult(t, run("run"), cold)
	if n := calls(); n != 2 {
		t.Fatalf("file removal did not invalidate the scan: %d calls", n)
	}
	writeFile(t, file, "package sub\n\nfunc Broken() int { return \"s\" }\n")
	got := run("run")
	if got.code != 1 || !strings.Contains(got.stdout, "sub/q.go") || !strings.Contains(got.stdout, "[typecheck]") {
		t.Fatalf("new package not checked: %+v", got)
	}
}

func TestCleanResultRespectsConfiguration(t *testing.T) {
	t.Parallel()
	dir, run, calls := cleanModule(t)
	file := filepath.Join(dir, "p.go")
	writeFile(t, file, strings.Replace(readFile(t, file), "receive", "rec"+"ieve", 1))
	toml := filepath.Join(dir, "gglint.toml")
	writeFile(t, toml, "disable = [\"misspell\"]\n")
	cold := run("run")
	if cold.code != 0 {
		t.Fatalf("disabled rule: %+v", cold)
	}
	assertResult(t, run("run"), cold)
	if n := calls(); n != 1 {
		t.Fatalf("expected one vet command with the rule disabled, got %d", n)
	}
	writeFile(t, toml, "bogus = 1\n")
	if got := run("run"); got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, "bogus") {
		t.Fatalf("invalid configuration: %+v", got)
	}
	writeFile(t, toml, "mode = \"standard\"\n")
	if got := run("run"); got.code != 1 || !strings.Contains(got.stdout, "[misspell]") {
		t.Fatalf("re-enabled rule: %+v", got)
	}
}

func TestCleanResultBypassesRepairsAndOtherScopes(t *testing.T) {
	t.Parallel()
	_, run, calls := cleanModule(t)
	cold := run("run")
	if cold.code != 0 {
		t.Fatalf("cold: %+v", cold)
	}
	for _, args := range [][]string{{"run", "."}, {"run", "-fix"}} {
		before := calls()
		assertResult(t, run(args...), cold)
		if calls() <= before {
			t.Errorf("%v reused an ordinary clean result", args)
		}
	}
}

func TestCleanResultInterruptBeforePublication(t *testing.T) {
	t.Parallel()
	dir, run, calls := cleanModule(t)
	marker := filepath.Join(dir, ".interrupt-coverage")
	writeFile(t, marker, "")
	assertResult(t, run("run"), result{code: 3, stderr: "gglint: interrupted\n"})
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	assertResult(t, run("run"), result{stdout: "gglint: 0 findings in 0 files (mode standard)\n"})
	if n := calls(); n != 2 {
		t.Fatalf("interrupted attempt seeded reuse: %d vet calls", n)
	}
}

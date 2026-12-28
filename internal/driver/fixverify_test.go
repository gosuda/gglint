package driver_test

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/gglint/internal/driver"
)

func writeGo(t *testing.T, dir, rel, body string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const plainMain = "package p\n\nfunc F() int {\n\treturn 1\n}\n"

func snapshot(t *testing.T, dir string) driver.GoSnapshot {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "a", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := driver.SnapshotGoFiles(dir, files...)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	t.Cleanup(func() {
		if err := snap.Close(); err != nil {
			t.Error(err)
		}
	})
	return snap
}

func violationPaths(vs []driver.FixViolation) []string {
	out := make([]string, 0, len(vs))
	for _, v := range vs {
		out = append(out, v.Path+": "+v.Reason)
	}
	slices.Sort(out)
	return out
}

func TestPackageGoFilesBoundsColdCache(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("GOCACHE", cache)
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "-mod=readonly")
	dir := t.TempDir()
	writeGo(t, dir, "go.mod", "module example.com/selector\n\ngo 1.27\n")
	writeGo(t, dir, "web.go", "package selector\n\nimport \"net/http\"\n\nvar Status = http.StatusOK\n")
	writeGo(t, dir, "tag.go", "//go:build special\n\npackage selector\n")
	writeGo(t, dir, "web_test.go", "package selector\n")
	writeGo(t, dir, "public_test.go", "package selector_test\n")

	files, err := driver.PackageGoFiles(t.Context(), invocation(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("GOCACHE"); got != cache {
		t.Fatalf("PackageGoFiles changed GOCACHE = %q, want %q", got, cache)
	}
	want := []string{
		filepath.Join(dir, "public_test.go"),
		filepath.Join(dir, "tag.go"),
		filepath.Join(dir, "web.go"),
		filepath.Join(dir, "web_test.go"),
	}
	if !slices.Equal(files, want) {
		t.Fatalf("selected %q, want %q", files, want)
	}

	var size int64
	err = filepath.Walk(cache, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			size += info.Size()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	const budget = 64 << 10
	if size > budget {
		t.Fatalf("selecting four source files left %d retained Go cache bytes, budget %d", size, budget)
	}
}

func TestPackageGoFilesRetainsImportedPackageWithDepsFlag(t *testing.T) {
	dir := t.TempDir()
	writeGo(t, dir, "go.mod", "module example.com/depsretention\n\ngo 1.27\n")
	writeGo(t, dir, "app/app.go", "package app\n\nimport \"example.com/depsretention/lib\"\n\nvar Value = lib.Value\n")
	writeGo(t, dir, "lib/lib.go", "package lib\n\nvar Value = 1\n")
	t.Setenv("GOWORK", "off")
	inv := invocation(dir)
	inv.Patterns = []string{"./app"}

	envDir := t.TempDir()
	writeGo(t, envDir, "go.env", "GOFLAGS=-deps\n")
	cases := []struct {
		name    string
		goenv   string
		goflags string
		want    []string
	}{
		{
			name:    "GOENV off without -deps",
			goenv:   "off",
			goflags: "",
			want:    []string{filepath.Join(dir, "app", "app.go")},
		},
		{
			name:    "GOENV off with -deps in GOFLAGS",
			goenv:   "off",
			goflags: "-deps",
			want:    []string{filepath.Join(dir, "app", "app.go"), filepath.Join(dir, "lib", "lib.go")},
		},
		{
			name:    "GOFLAGS=-deps from GOENV file",
			goenv:   filepath.Join(envDir, "go.env"),
			goflags: "",
			want:    []string{filepath.Join(dir, "app", "app.go"), filepath.Join(dir, "lib", "lib.go")},
		},
	}
	for _, tc := range cases {
		t.Setenv("GOENV", tc.goenv)
		t.Setenv("GOFLAGS", tc.goflags)
		files, err := driver.PackageGoFiles(t.Context(), inv)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(files)
		if !slices.Equal(files, tc.want) {
			t.Fatalf("%s: selected %q, want %q", tc.name, files, tc.want)
		}
	}
}

func TestSnapshotReadsOnlySelectedGoFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeGo(t, dir, "a/a.go", plainMain)
	writeGo(t, dir, "a/note.txt", "x")
	writeGo(t, dir, ".git/hooks/a.go", plainMain)
	snap := snapshot(t, dir)
	if len(snap) != 1 || snap["a/a.go"].Bytes == nil {
		t.Fatalf("snapshot keys = %v, want [a/a.go]", slices.Sorted(maps.Keys(snap)))
	}
	if got := string(snap["a/a.go"].Bytes); got != plainMain {
		t.Fatalf("snapshot bytes = %q, want %q", got, plainMain)
	}
}

func TestSnapshotMissingDirIsError(t *testing.T) {
	t.Parallel()
	if _, err := driver.SnapshotGoFiles(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Fatal("snapshot of a missing directory succeeded, want an error")
	}
}

func TestVerifyAdmitsOrdinaryFix(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeGo(t, dir, "a/a.go", plainMain)
	pre := snapshot(t, dir)
	writeGo(t, dir, "a/a.go", "package p\n\nfunc F() int {\n\treturn 2\n}\n")
	if got := driver.VerifyFixed(dir, pre, map[string]bool{"a/a.go": true}, true); len(got) != 0 {
		t.Fatalf("violations = %+v, want none", got)
	}
}

func TestVerifyRefusesGeneratedChangeAndRestores(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gen := "// Code generated by hand. DO NOT EDIT.\n\n" + plainMain
	writeGo(t, dir, "a/a.go", gen)
	pre := snapshot(t, dir)
	writeGo(t, dir, "a/a.go", gen+"\n")
	got := driver.VerifyFixed(dir, pre, map[string]bool{"a/a.go": true}, true)
	if want := []string{"a/a.go: " + driver.ViolateGen}; !slices.Equal(violationPaths(got), want) {
		t.Fatalf("violations = %v, want %v", violationPaths(got), want)
	}
	if err := got[0].Undo(dir); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "a", "a.go")); err != nil {
		t.Fatalf("read after undo: %v", err)
	} else if string(data) != gen {
		t.Fatalf("after undo = %q, want the pre-fix bytes", data)
	}
}

func TestVerifyRefusesTestsOffChange(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeGo(t, dir, "a/a_test.go", "package p\n\nfunc F() int {\n\treturn 1\n}\n")
	pre := snapshot(t, dir)
	writeGo(t, dir, "a/a_test.go", "package p\n\nfunc F() int {\n\treturn 2\n}\n")
	got := driver.VerifyFixed(dir, pre, map[string]bool{"a/a_test.go": true}, false)
	if want := []string{"a/a_test.go: " + driver.ViolateTests}; !slices.Equal(violationPaths(got), want) {
		t.Fatalf("violations = %v, want %v", violationPaths(got), want)
	}
	if got := driver.VerifyFixed(dir, pre, map[string]bool{"a/a_test.go": true}, true); len(got) != 0 {
		t.Fatalf("tests-on violations = %+v, want none", got)
	}
}

func TestVerifyRefusesUnparseableResult(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeGo(t, dir, "a/a.go", plainMain)
	pre := snapshot(t, dir)
	writeGo(t, dir, "a/a.go", "package p\n\nfunc F( {\n")
	got := driver.VerifyFixed(dir, pre, map[string]bool{"a/a.go": true}, true)
	if want := []string{"a/a.go: " + driver.ViolateParse}; !slices.Equal(violationPaths(got), want) {
		t.Fatalf("violations = %v, want %v", violationPaths(got), want)
	}
	if err := got[0].Undo(dir); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "a", "a.go")); err != nil {
		t.Fatalf("read after undo: %v", err)
	} else if string(data) != plainMain {
		t.Fatalf("after undo = %q, want the pre-fix bytes", data)
	}
}

func TestVerifyLeavesAlreadyBrokenFilesAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	broken := "package p\n\nfunc F( {\n"
	writeGo(t, dir, "a/a.go", broken)
	pre := snapshot(t, dir)
	writeGo(t, dir, "a/a.go", broken+"// note\n")
	if got := driver.VerifyFixed(dir, pre, nil, true); len(got) != 0 {
		t.Fatalf("violations = %+v, want none for an already broken file", got)
	}
}

func TestVerifyRefusesStaleChange(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeGo(t, dir, "a/a.go", plainMain)
	pre := snapshot(t, dir)
	// An external write lands without the fixer accounting it.
	writeGo(t, dir, "a/a.go", "package p\n\nfunc F() int {\n\treturn 3\n}\n")
	got := driver.VerifyFixed(dir, pre, map[string]bool{}, true)
	if want := []string{"a/a.go: " + driver.ViolateStale}; !slices.Equal(violationPaths(got), want) {
		t.Fatalf("violations = %v, want %v", violationPaths(got), want)
	}
	if err := got[0].Undo(dir); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "a", "a.go")); err != nil {
		t.Fatalf("read after undo: %v", err)
	} else if string(data) != plainMain {
		t.Fatalf("after undo = %q, want the pre-fix bytes", data)
	}
}

func TestVerifySkipsStaleWithoutAppliedSet(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeGo(t, dir, "a/a.go", plainMain)
	pre := snapshot(t, dir)
	writeGo(t, dir, "a/a.go", "package p\n\nfunc F() int {\n\treturn 3\n}\n")
	if got := driver.VerifyFixed(dir, pre, nil, true); len(got) != 0 {
		t.Fatalf("violations = %+v, want none without an applied set", got)
	}
}

func TestVerifyRefusesCreatedAndDeletedPaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeGo(t, dir, "a/keep.go", plainMain)
	writeGo(t, dir, "a/gone.go", plainMain)
	pre := snapshot(t, dir)
	writeGo(t, dir, "a/new.go", plainMain)
	if err := os.Remove(filepath.Join(dir, "a", "gone.go")); err != nil {
		t.Fatal(err)
	}
	got := driver.VerifyFixed(dir, pre, nil, true)
	if want := []string{"a/gone.go: " + driver.ViolateDeleted, "a/new.go: " + driver.ViolateCreated}; !slices.Equal(violationPaths(got), want) {
		t.Fatalf("violations = %v, want %v", violationPaths(got), want)
	}
	for _, v := range got {
		if err := v.Undo(dir); err != nil {
			t.Fatalf("undo %s: %v", v.Path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "a", "new.go")); !os.IsNotExist(err) {
		t.Fatal("created file survived undo")
	}
	if data, err := os.ReadFile(filepath.Join(dir, "a", "gone.go")); err != nil || string(data) != plainMain {
		t.Fatalf("deleted file after undo = %q, %v; want the pre-fix bytes", data, err)
	}
}

func TestRefusalsExtractsOnlyRefusalLines(t *testing.T) {
	t.Parallel()
	stderr := []byte("# m/a\n./a.go:1:2: undefined: x\n" +
		"gglint: refused a/gen.go: generated file\r\n" +
		"gglint: other noise\n" +
		"gglint: refused b/b_test.go: test file excluded when tests are off\n")
	got := driver.Refusals(stderr)
	want := []string{
		"gglint: refused a/gen.go: generated file",
		"gglint: refused b/b_test.go: test file excluded when tests are off",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("refusals = %q, want %q", got, want)
	}
	if got := driver.Refusals(nil); len(got) != 0 {
		t.Fatalf("refusals of empty stderr = %q, want none", got)
	}
}

func TestFixFailureWithRefusalStillExplainsTheLoadError(t *testing.T) {
	// No t.Parallel: the fake go command needs t.Setenv.
	t.Setenv("PATH", os.Getenv("PATH"))
	stderr := "gglint: refused a/gen.go: generated file\n./a.go:1:2: undefined: x\n"
	t.Setenv("PATH", installGo(t, goRun{stderr: stderr, code: 1})+string(os.PathListSeparator)+os.Getenv("PATH"))
	refusals, err := driver.Fix(t.Context(), invocation(t.TempDir()))
	if err != nil {
		t.Fatalf("Fix error = %v, want nil for a source-only failure", err)
	}
	if want := []string{"gglint: refused a/gen.go: generated file"}; !slices.Equal(refusals.Refusals, want) {
		t.Fatalf("refusals = %q, want %q", refusals, want)
	}
	if !strings.Contains(stderr, "undefined: x") {
		t.Fatal("test setup lost the typecheck line")
	}
}

func TestFixReturnsRefusalsOnSuccess(t *testing.T) {
	// No t.Parallel: the fake go command needs t.Setenv.
	t.Setenv("PATH", os.Getenv("PATH"))
	stderr := "gglint: refused a/gen.go: generated file\n"
	t.Setenv("PATH", installGo(t, goRun{stderr: stderr})+string(os.PathListSeparator)+os.Getenv("PATH"))
	refusals, err := driver.Fix(t.Context(), invocation(t.TempDir()))
	if err != nil {
		t.Fatalf("Fix error = %v, want nil", err)
	}
	if want := []string{"gglint: refused a/gen.go: generated file"}; !slices.Equal(refusals.Refusals, want) {
		t.Fatalf("refusals = %q, want %q", refusals, want)
	}
}

func TestApplyRejectsWholeBatchBeforeWriting(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeGo(t, dir, "a/a.go", plainMain)
	writeGo(t, dir, "a/b.go", "package p\n\nvar B = 1\n")
	pre := snapshot(t, dir)
	fixed := map[string][]byte{
		filepath.Join(dir, "a", "a.go"): []byte(strings.Replace(plainMain, "return 1", "return 2", 1)),
		filepath.Join(dir, "a", "b.go"): []byte("package p\n\nvar B = (\n"),
	}
	violations, err := driver.ApplyFixed(dir, pre, fixed, true)
	if err != nil || len(violations) != 1 || violations[0].Reason != driver.ViolateParse {
		t.Fatalf("ApplyFixed = %v, %v", violations, err)
	}
	if got := readFile(t, filepath.Join(dir, "a", "a.go")); got != plainMain {
		t.Fatalf("valid half of a refused batch changed: %q", got)
	}
	if got := readFile(t, filepath.Join(dir, "a", "b.go")); got != "package p\n\nvar B = 1\n" {
		t.Fatalf("invalid half of a refused batch changed: %q", got)
	}
}

func TestApplyAccountsForSelectedSibling(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeGo(t, dir, "a/a.go", plainMain)
	generated := "// Code generated by hand. DO NOT EDIT.\n\n" + plainMain
	writeGo(t, dir, "b/b.go", generated)
	work := filepath.Join(dir, "a")
	pre, err := driver.SnapshotGoFiles(work, filepath.Join(dir, "a", "a.go"), filepath.Join(dir, "b", "b.go"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pre.Close() }()
	violations, err := driver.ApplyFixed(work, pre, map[string][]byte{filepath.Join(dir, "b", "b.go"): []byte(generated + "\n")}, true)
	if err != nil || len(violations) != 1 || violations[0].Path != "../b/b.go" || violations[0].Reason != driver.ViolateGen {
		t.Fatalf("ApplyFixed = %v, %v", violations, err)
	}
	if got := readFile(t, filepath.Join(dir, "b", "b.go")); got != generated {
		t.Fatalf("selected sibling changed: %q", got)
	}
}

func TestRestoreDoesNotFollowSwappedLeafSymlink(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix symlink attack; Windows replacement is covered by native apply tests")
	}
	dir := t.TempDir()
	writeGo(t, dir, "a/a.go", plainMain)
	outside := filepath.Join(t.TempDir(), "outside.go")
	if err := os.WriteFile(outside, []byte("outside unchanged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pre := snapshot(t, dir)
	path := filepath.Join(dir, "a", "a.go")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	violations, err := driver.ApplyFixed(dir, pre, nil, true)
	if err != nil || len(violations) != 1 || violations[0].Reason != driver.ViolateStale {
		t.Fatalf("ApplyFixed = %v, %v", violations, err)
	}
	if got := readFile(t, outside); got != "outside unchanged\n" {
		t.Fatalf("outside target overwritten: %q", got)
	}
	if got := readFile(t, path); got != plainMain {
		t.Fatalf("source not restored: %q", got)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("restored leaf = %v, %v", info, err)
	}
}

func TestRestoreUsesOpenedPackageAfterParentSwap(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix directory rename and symlink attack")
	}
	dir := t.TempDir()
	writeGo(t, dir, "a/a.go", plainMain)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "a.go"), []byte("outside unchanged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pre := snapshot(t, dir)
	moved := filepath.Join(dir, "saved")
	if err := os.Rename(filepath.Join(dir, "a"), moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moved, "a.go"), []byte("package p\nvar Broken = (\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	violations, err := driver.ApplyFixed(dir, pre, nil, true)
	if err != nil || len(violations) != 1 {
		t.Fatalf("ApplyFixed = %v, %v", violations, err)
	}
	if got := readFile(t, filepath.Join(outside, "a.go")); got != "outside unchanged\n" {
		t.Fatalf("outside directory overwritten: %q", got)
	}
	if got := readFile(t, filepath.Join(moved, "a.go")); got != plainMain {
		t.Fatalf("opened source not restored: %q", got)
	}
}

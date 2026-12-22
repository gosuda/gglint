package driver_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/gosuda/gglint/internal/driver"
)

func TestSnapshotReleasesSkippedDirectories(t *testing.T) {
	t.Parallel()
	// Run without garbage collection so finalizers cannot hide a missed Close.
	const child = "GGLINT_TEST_SNAPSHOT_FDS"
	if os.Getenv(child) != "1" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestSnapshotReleasesSkippedDirectories$")
		cmd.Env = append(os.Environ(), child+"=1", "GOGC=off", "GOMEMLIMIT=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("snapshot descriptor check: %v\n%s", err, out)
		}
		return
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeGo(t, dir, "mixed/real.go", plainMain)
	if mkdirErr := os.Mkdir(filepath.Join(dir, "skipped"), 0o700); mkdirErr != nil {
		t.Fatal(mkdirErr)
	}
	for _, parent := range []string{"mixed", "skipped"} {
		if linkErr := os.Symlink(filepath.Join(dir, "mixed", "real.go"), filepath.Join(dir, parent, "link.go")); linkErr != nil {
			t.Fatal(linkErr)
		}
	}
	files := []string{"mixed/link.go", "mixed/real.go", "skipped/link.go"}
	pre, err := driver.SnapshotGoFiles(dir, files...)
	if err != nil {
		t.Fatal(err)
	}
	checkSnapshotHandles(t, dir, 1)
	if err := pre.Close(); err != nil {
		t.Fatal(err)
	}
	checkSnapshotHandles(t, dir, 0)

	// Sort the missing source last so both package handles are open.
	files = append(files, "skipped/missing.go")
	if _, err := driver.SnapshotGoFiles(dir, files...); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing source error = %v", err)
	}
	checkSnapshotHandles(t, dir, 0)
}

func checkSnapshotHandles(t *testing.T, dir string, wantMixed int) {
	t.Helper()
	const proc = "/proc/self/fd"
	entries, err := os.ReadDir(proc)
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int)
	for _, entry := range entries {
		target, err := os.Readlink(filepath.Join(proc, entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		counts[target]++
	}
	if got := counts[filepath.Join(dir, "skipped")]; got != 0 {
		t.Errorf("skipped directory has %d open handles, want none", got)
	}
	if got := counts[filepath.Join(dir, "mixed")]; got != wantMixed {
		t.Errorf("mixed directory has %d open handles, want %d", got, wantMixed)
	}
}

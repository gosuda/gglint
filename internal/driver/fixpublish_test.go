package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestActiveSelectionWinsInEitherOrder(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, first := range []bool{false, true} {
		files := sourceSelection{}
		files.add(dir, first, []string{"a.go"})
		files.add(dir, !first, []string{"a.go"})
		if !files[filepath.Join(dir, "a.go")] {
			t.Fatalf("active file excluded with first active = %v", first)
		}
	}
}

func TestVerifyPublishedContentsAndRollback(t *testing.T) {
	t.Parallel()
	const (
		original = "package p\n\nfunc B() int { return 1 }\n"
		approved = "package p\n\nfunc B() int { return 2 }\n"
		other    = "package p\n\nfunc B() int { return 3 }\n"
		first    = "package p\n\nvar A = 1\n"
		changed  = "package p\n\nvar A = 2\n"
	)
	for _, tc := range []struct {
		name, actual string
		unedited     bool
		blockRestore bool
	}{
		{name: "exact", actual: approved},
		{name: "preimage", actual: original},
		{name: "unexpected bytes", actual: other},
		{name: "changed unedited file", actual: other, unedited: true},
		{name: "rollback failure", blockRestore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeSource(t, dir, "a.go", first)
			writeSource(t, dir, "b.go", original)
			stage := map[string]string{"a.go": changed}
			if !tc.unedited {
				stage["b.go"] = approved
			}
			pre, batch, published := publishForTest(t, dir, stage)
			if tc.blockRestore {
				path := filepath.Join(dir, "b.go")
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			} else {
				writeSource(t, dir, "b.go", tc.actual)
			}
			vs, err := verifyPublished(dir, pre, batch, published, true)
			if tc.blockRestore {
				if err == nil || !strings.Contains(err.Error(), "b.go") {
					t.Fatalf("missing rollback error for b.go: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if tc.actual == approved {
				if len(vs) != 0 {
					t.Fatalf("approved bytes rejected: %v", vs)
				}
				checkSource(t, dir, "a.go", changed)
				checkSource(t, dir, "b.go", approved)
				return
			}
			if len(vs) != 1 || vs[0].Path != "b.go" || vs[0].Reason != ViolateStale {
				t.Fatalf("violations = %v, want one stale b.go", vs)
			}
			checkSource(t, dir, "a.go", first)
			if !tc.blockRestore {
				checkSource(t, dir, "b.go", original)
			}
		})
	}
}

func publishForTest(t *testing.T, dir string, stage map[string]string) (GoSnapshot, *stageBatch, []FixViolation) {
	t.Helper()
	pre, err := SnapshotGoFiles(dir, "a.go", "b.go")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := pre.Close(); err != nil {
			t.Error(err)
		}
	})
	batch := &stageBatch{applied: map[string]bool{}, contents: map[string][]byte{}}
	var published []FixViolation
	for _, path := range []string{"a.go", "b.go"} {
		data, ok := stage[path]
		if !ok {
			continue
		}
		if vs, err := batch.add(dir, pre, true, path, []byte(data)); err != nil || len(vs) != 0 {
			t.Fatalf("add %s: %v, %v", path, vs, err)
		}
		if err := replaceSource(pre[path], batch.contents[path]); err != nil {
			t.Fatal(err)
		}
		published = append(published, FixViolation{Path: path, Pre: pre[path].Bytes, file: pre[path]})
	}
	return pre, batch, published
}

func writeSource(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func checkSource(t *testing.T, dir, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(got) != want {
		t.Fatalf("%s = %q, %v, want %q", name, got, err, want)
	}
}

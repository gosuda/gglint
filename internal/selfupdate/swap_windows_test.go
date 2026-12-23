package selfupdate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSwapRestoresExecutableAfterSecondRenameFails(t *testing.T) {
	t.Parallel()
	exe := filepath.Join(t.TempDir(), "gglint.exe")
	if err := os.WriteFile(exe, []byte("original"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := swap(exe+".missing", exe); err == nil {
		t.Fatal("swap succeeded without a replacement")
	}
	if got, err := os.ReadFile(exe); err != nil || string(got) != "original" {
		t.Fatalf("rollback: got %q, err %v", got, err)
	}
}

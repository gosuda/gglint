package cli_test

import (
	json "encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func isolateFingerprintTools(t *testing.T, dir string) string {
	t.Helper()
	tools := t.TempDir()
	for _, name := range []string{"compile", "asm", "objdump"} {
		writeFile(t, filepath.Join(tools, name), name)
	}
	cmd := exec.CommandContext(t.Context(), "go", "env", "-json")
	cmd.Dir = dir
	cmd.Env = append(childEnv(t, dir), "GOENV=off", "GOFLAGS=", "GOCACHEPROG=", "GOCACHE="+t.TempDir())
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	env := make(map[string]string)
	if err = json.Unmarshal(out, &env); err != nil {
		t.Fatal(err)
	}
	env["GOTOOLDIR"] = tools
	data, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, ".go-env.json"), string(data))
	return tools
}

func TestCleanResultTracksObjdump(t *testing.T) {
	t.Parallel()
	dir, run, calls := cleanModule(t)
	tools := isolateFingerprintTools(t, dir)
	objdump := filepath.Join(tools, "objdump")
	check := func(want int) {
		t.Helper()
		assertResult(t, run("run"), result{stdout: "gglint: 0 findings in 0 files (mode standard)\n"})
		if got := calls(); got != want {
			t.Fatalf("got %d vet calls, want %d", got, want)
		}
	}
	check(1)
	check(1)
	replacement := filepath.Join(tools, "replacement")
	writeFile(t, replacement, "changed")
	if err := os.Rename(replacement, objdump); err != nil {
		t.Fatal(err)
	}
	check(2)
	check(2)
	if err := os.Remove(objdump); err != nil {
		t.Fatal(err)
	}
	check(3)
	check(3)
	writeFile(t, objdump, "restored")
	check(4)
	check(4)
}

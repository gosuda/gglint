package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/gglint/internal/config"
)

const misspellWord = "rec" + "ieve"

const misspellWireTemplate = `package wire

import _ "embed"

// receive the wire payload.

//go:generate echo TOKEN

//go:embed TOKEN.txt
var Asset string

const WireKey = "TOKEN" // receive
`

const misspellWireAsset = "embedded " + misspellWord + " payload\n"

const misspellWireTest = `package wire

import "testing"

func TestWireKeyAndAsset(t *testing.T) {
	if WireKey != "TOKEN" {
		t.Fatalf("WireKey = %q, want %q", WireKey, "TOKEN")
	}
	if Asset != "embedded TOKEN payload\n" {
		t.Fatalf("Asset = %q, want %q", Asset, "embedded TOKEN payload\n")
	}
}
`

func TestFixMisspellOnlyEditsProseComments(t *testing.T) {
	t.Parallel()
	toml := onlyRulesConfig(t, config.Standard, "misspell")
	dir := workspace(t, toml)
	pkg := filepath.Join(dir, "wire")
	if err := os.Mkdir(pkg, 0o750); err != nil {
		t.Fatal(err)
	}
	misspellWireWant := strings.ReplaceAll(misspellWireTemplate, "TOKEN", misspellWord)
	misspellWireSource := strings.ReplaceAll(misspellWireWant, "receive", misspellWord)
	assetPath := filepath.Join(pkg, misspellWord+".txt")
	writeFile(t, filepath.Join(pkg, "wire.go"), misspellWireSource)
	writeFile(t, filepath.Join(pkg, "wire_test.go"), strings.ReplaceAll(misspellWireTest, "TOKEN", misspellWord))
	writeFile(t, assetPath, misspellWireAsset)
	want := result{stdout: agentSummary(0, 0, ""), stderr: configLine(toml)}
	runEditedPackage := func() {
		check := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-run", "^TestWireKeyAndAsset$", "./wire")
		check.Dir, check.Env = dir, childEnv(t, dir)
		if output, err := check.CombinedOutput(); err != nil {
			t.Fatalf("edited wire package does not pass: %v\n%s", err, output)
		}
	}
	assertResult(t, gglint(t, dir, "run", "-fix", "./wire"), want)
	if got := readFile(t, filepath.Join(pkg, "wire.go")); got != misspellWireWant {
		t.Fatalf("fixed wire.go:\n got: %q\nwant: %q", got, misspellWireWant)
	}
	if got := readFile(t, assetPath); got != misspellWireAsset {
		t.Fatalf("asset changed:\n got: %q\nwant: %q", got, misspellWireAsset)
	}
	runEditedPackage()
	assertResult(t, gglint(t, dir, "run", "-fix", "./wire"), want)
	if got := readFile(t, filepath.Join(pkg, "wire.go")); got != misspellWireWant {
		t.Fatalf("second fix changed wire.go:\n got: %q\nwant: %q", got, misspellWireWant)
	}
	if got := readFile(t, assetPath); got != misspellWireAsset {
		t.Fatalf("second fix changed asset:\n got: %q\nwant: %q", got, misspellWireAsset)
	}
	runEditedPackage()
}

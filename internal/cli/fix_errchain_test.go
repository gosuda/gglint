package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/gglint/internal/config"
)

const errChainSource = `package echain

import (
	"errors"
	"fmt"
)

var ErrRepeated = errors.New("plain repeated")

var ErrFirst = errors.New("plain first")

var ErrSecond = errors.New("plain second")

var ErrKept = errors.New("plain kept")

var ErrIndexed = errors.New("idx")

func Repeated(err error) error {
	return fmt.Errorf("%[1]s / %[1]v", err.Error())
}

func Independent(first, second, kept error) error {
	return fmt.Errorf("%s / %v / %w", first.Error(), second.Error(), kept)
}

func IndexedWidth(err, other error) error {
	return fmt.Errorf("%% %[1]*[2]s / %[2]v / %[3]w", 5, err.Error(), other)
}

func Mixed(err error) error {
	return fmt.Errorf("%[1]s / %[1]T", err.Error())
}
`

const errChainWant = `package echain

import (
	"errors"
	"fmt"
)

var ErrRepeated = errors.New("plain repeated")

var ErrFirst = errors.New("plain first")

var ErrSecond = errors.New("plain second")

var ErrKept = errors.New("plain kept")

var ErrIndexed = errors.New("idx")

func Repeated(err error) error {
	return fmt.Errorf("%[1]w / %[1]w", err)
}

func Independent(first, second, kept error) error {
	return fmt.Errorf("%w / %w / %w", first, second, kept)
}

func IndexedWidth(err, other error) error {
	return fmt.Errorf("%% %[1]*[2]w / %[2]w / %[3]w", 5, err, other)
}

func Mixed(err error) error {
	return fmt.Errorf("%[1]s / %[1]T", err.Error())
}
`

const errChainProbeTest = `package echain

import (
	"errors"
	"testing"
)

func TestErrChainFixProbe(t *testing.T) {
	repeated := Repeated(ErrRepeated)
	if got := repeated.Error(); got != "plain repeated / plain repeated" {
		t.Fatalf("Repeated text = %q, want %q", got, "plain repeated / plain repeated")
	}
	if !errors.Is(repeated, ErrRepeated) {
		t.Fatal("Repeated does not wrap ErrRepeated")
	}
	independent := Independent(ErrFirst, ErrSecond, ErrKept)
	if got := independent.Error(); got != "plain first / plain second / plain kept" {
		t.Fatalf("Independent text = %q, want %q", got, "plain first / plain second / plain kept")
	}
	for _, target := range []error{ErrFirst, ErrSecond, ErrKept} {
		if !errors.Is(independent, target) {
			t.Fatalf("Independent does not wrap %v", target)
		}
	}
	indexed := IndexedWidth(ErrIndexed, ErrKept)
	if got := indexed.Error(); got != "%   idx / idx / plain kept" {
		t.Fatalf("IndexedWidth text = %q, want %q", got, "%   idx / idx / plain kept")
	}
	if !errors.Is(indexed, ErrIndexed) {
		t.Fatal("IndexedWidth does not wrap ErrIndexed")
	}
	if !errors.Is(indexed, ErrKept) {
		t.Fatal("IndexedWidth does not wrap ErrKept")
	}
	mixed := Mixed(ErrRepeated)
	if got := mixed.Error(); got != "plain repeated / string" {
		t.Fatalf("Mixed text = %q, want %q", got, "plain repeated / string")
	}
	if errors.Is(mixed, ErrRepeated) {
		t.Fatal("Mixed wraps ErrRepeated")
	}
}
`

func TestFixErrChainSecondPassStableForReusedOperands(t *testing.T) {
	t.Parallel()
	toml := onlyRulesConfig(t, config.Standard, "err_chain_reset")
	dir := workspace(t, toml)
	pkg := filepath.Join(dir, "echain")
	if err := os.Mkdir(pkg, 0o750); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(pkg, "echain.go"), errChainSource)
	writeFile(t, filepath.Join(pkg, "echain_probe_test.go"), errChainProbeTest)

	before := gglint(t, dir, "run", "./echain")
	if before.code != 1 || before.stderr != configLine(toml) {
		t.Fatalf("pre-fix exit %d, stderr %q; want exit 1, stderr %q", before.code, before.stderr, configLine(toml))
	}
	if n := strings.Count(before.stdout, "[err_chain_reset]"); n != 4 {
		t.Fatalf("pre-fix err_chain_reset findings = %d, want 4: %q", n, before.stdout)
	}

	mixed := expect{
		file:    "echain/echain.go",
		needle:  `fmt.Errorf("%[1]s / %[1]T", err.Error())`,
		message: "fmt.Errorf passes err.Error(): pass the error itself with %w to keep the error chain",
		token:   "err_chain_reset",
	}
	want := result{
		code:   1,
		stdout: mixed.text(t, dir) + agentSummary(1, 1, " err_chain_reset=1"),
		stderr: configLine(toml),
	}
	runEditedPackage := func() {
		check := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-run", "^TestErrChainFixProbe$", "./echain")
		check.Dir, check.Env = dir, childEnv(t, dir)
		if output, err := check.CombinedOutput(); err != nil {
			t.Fatalf("edited echain package does not pass: %v\n%s", err, output)
		}
	}

	assertResult(t, gglint(t, dir, "run", "-fix", "./echain"), want)
	if got := readFile(t, filepath.Join(pkg, "echain.go")); got != errChainWant {
		t.Fatalf("first fix echain.go:\n got: %q\nwant: %q", got, errChainWant)
	}
	runEditedPackage()

	assertResult(t, gglint(t, dir, "run", "-fix", "./echain"), want)
	if got := readFile(t, filepath.Join(pkg, "echain.go")); got != errChainWant {
		t.Fatalf("second fix changed echain.go:\n got: %q\nwant: %q", got, errChainWant)
	}
	runEditedPackage()

	assertResult(t, gglint(t, dir, "run", "./echain"), want)
}

package cli_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/gglint/internal/config"
)

const errdropFactsDepSource = `package dep

import "errors"

type Copy struct{ err error }

func (w Copy) Save() error {
	w.err = errors.New("lost")
	return w.err
}

func (w Copy) Err() error { return w.err }

func PersistCopy(copied Copy) error {
	copied.Save()
	return nil
}

type slot struct{ err error }

type Shared struct{ *slot }

func (w Shared) Save() error {
	w.err = errors.New("retained")
	return w.err
}

func (w Shared) Err() error { return w.err }

func PersistShared(shared Shared) error {
	shared.Save()
	return nil
}

type Printer struct{ err error }

func (p *Printer) Write() error {
	if p.err == nil {
		p.err = errors.New("retained")
	}
	return p.err
}

func (p *Printer) Flush() error { return p.err }

func PersistPrinter(printer *Printer) error {
	printer.Write()
	return nil
}
`

const errdropFactsUserSource = `package user

import "example.com/modes/dep"

func PersistImportedCopy(imported dep.Copy) error {
	imported.Save()
	return nil
}

func PersistImportedShared(importedShared dep.Shared) error {
	importedShared.Save()
	return nil
}

func PersistImportedPrinter(importedPrinter *dep.Printer) error {
	importedPrinter.Write()
	return nil
}
`

func TestErrdropCopiedSaveWarnsLocallyAndAcrossImportColdAndWarm(t *testing.T) {
	t.Parallel()
	toml := onlyRulesConfig(t, config.Standard, "errdrop")
	dir := workspace(t, toml)
	for path, source := range map[string]string{
		"dep/dep.go":   errdropFactsDepSource,
		"user/user.go": errdropFactsUserSource,
	} {
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		writeFile(t, full, source)
	}
	cold, _ := lintJSONStderr(t, dir, configLine(toml), "./dep", "./user")
	warm, _ := lintJSONStderr(t, dir, configLine(toml), "./dep", "./user")
	if !slices.Equal(warm.Findings, cold.Findings) {
		t.Fatalf("warm findings %+v, cold findings %+v", warm.Findings, cold.Findings)
	}
	if len(cold.Findings) != 2 {
		t.Fatalf("findings %+v, want exactly the local and imported copied Save drops", cold.Findings)
	}
	for _, want := range []struct {
		file    string
		needle  string
		message string
	}{
		{file: "dep/dep.go", needle: "copied.Save()", message: "the error of copied.Save is dropped"},
		{file: "user/user.go", needle: "imported.Save()", message: "the error of imported.Save is dropped"},
	} {
		line, _ := position(t, dir, want.file, want.needle)
		f, found := findAt(cold, "errdrop", want.file, line)
		if !found {
			t.Errorf("no errdrop finding at %s:%d (%s)", want.file, line, want.needle)
			continue
		}
		if !strings.Contains(f.Message, want.message) {
			t.Errorf("finding at %s:%d message %q, want it to contain %q", want.file, line, f.Message, want.message)
		}
	}
	for _, quiet := range []struct {
		file   string
		needle string
	}{
		{file: "dep/dep.go", needle: "shared.Save()"},
		{file: "dep/dep.go", needle: "printer.Write()"},
		{file: "user/user.go", needle: "importedShared.Save()"},
		{file: "user/user.go", needle: "importedPrinter.Write()"},
	} {
		line, _ := position(t, dir, quiet.file, quiet.needle)
		if _, found := findAt(cold, "errdrop", quiet.file, line); found {
			t.Errorf("unexpected errdrop finding at quiet control %s:%d (%s)", quiet.file, line, quiet.needle)
		}
	}
}

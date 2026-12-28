package selfupdate_test

import (
	"bytes"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func installerRelease(t *testing.T) (server *httptest.Server, binary []byte) {
	t.Helper()
	dir := t.TempDir()
	const program = `package main
import "os"
func main() {
	if len(os.Args) != 2 || os.Args[1] != "version" { os.Exit(2) }
	os.Stdout.WriteString(os.Getenv("TEST_STAMP") + "\r\n")
	if os.Getenv("TEST_FAIL") != "" { os.Exit(1) }
}`
	src, exe := filepath.Join(dir, "stub.go"), filepath.Join(dir, "stub.exe")
	if err := os.WriteFile(src, []byte(program), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", exe, src).CombinedOutput(); err != nil {
		t.Fatalf("build installer fixture: %v\n%s", err, out)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	return releaseWith(t, runtime.GOOS, runtime.GOARCH, latest, string(data)), data
}

func TestInstaller(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" && runtime.GOOS != "darwin" ||
		runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("no release archive for this platform")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	srv, binary := installerRelease(t)
	t.Setenv("GGLINT_BASE_URL", srv.URL)
	t.Setenv("GGLINT_INSTALL_DIR", "local bin")
	t.Setenv("GGLINT_NO_MODIFY_PATH", "1")
	t.Setenv("CDPATH", ".")
	exe := "gglint"
	if runtime.GOOS == "windows" {
		exe += ".exe"
		t.Setenv("TEST_INSTALLER", filepath.Join(root, "install.ps1"))
	}
	const correct = "gglint " + latest + " go1.27.5"
	for _, tc := range []struct {
		name, stamp string
		success     bool
	}{
		{"pinned", correct, true},
		{"latest", correct, true},
		{"unset CDPATH", correct, true},
		{"wrong version", "gglint v9.9.8 go1.27.5", false},
		{"wrong program", "other " + latest + " go1.27.5", false},
		{"missing tag", "gglint go1.27.5", false},
		{"prefix", "gglint " + latest + "0 go1.27.5", false},
		{"empty", "", false},
		{"nonzero", correct, false},
		{"directory", correct, false},
		{"link to directory", correct, false},
		{"move failure", correct, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "local bin")
			dest := filepath.Join(bin, exe)
			prepareDestination(t, dest, tc.name)
			t.Setenv("GGLINT_VERSION", latest)
			if tc.name == "latest" {
				t.Setenv("GGLINT_VERSION", "")
			}
			t.Setenv("TEST_STAMP", tc.stamp)
			t.Setenv("TEST_FAIL", "")
			if tc.name == "nonzero" {
				t.Setenv("TEST_FAIL", "1")
			}
			cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "install.sh"))
			if runtime.GOOS == "windows" {
				cmd = exec.CommandContext(t.Context(), "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
					"$ErrorActionPreference='Stop'; Get-Content -Raw -LiteralPath $env:TEST_INSTALLER | Invoke-Expression")
			}
			cmd.Dir = dir
			if tc.name == "unset CDPATH" {
				cmd.Env = slices.DeleteFunc(cmd.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "CDPATH=") })
			}
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.success || bytes.Contains(out, []byte("Installed gglint")) != tc.success {
				t.Fatalf("install: %v\n%s", err, out)
			}
			verifyInstall(t, installResult{dest: dest, bin: bin, exe: exe, scenario: tc.name, success: tc.success, binary: binary, out: out})
		})
	}
}

type installResult struct {
	dest, bin, exe, scenario string
	success                  bool
	binary, out              []byte
}

func verifyInstall(t *testing.T, r installResult) {
	t.Helper()
	entries, err := os.ReadDir(r.bin)
	if err != nil || len(entries) != 1 || entries[0].Name() != r.exe {
		t.Fatalf("install directory: %v, %v", entries, err)
	}
	if r.scenario == "directory" || r.scenario == "link to directory" {
		if !bytes.Contains(r.out, []byte("is a directory")) {
			t.Fatalf("no directory diagnostic for %s:\n%s", r.scenario, r.out)
		}
		contents, err := os.ReadDir(r.dest)
		if err != nil || len(contents) != 1 || contents[0].Name() != "keep" {
			t.Fatalf("target directory contents changed: %v, %v", contents, err)
		}
		got, err := os.ReadFile(filepath.Join(r.dest, "keep"))
		if err != nil || string(got) != "untouched" {
			t.Fatalf("target file changed: got %q, %v", got, err)
		}
		return
	}
	want := []byte("previous")
	if r.success {
		want = r.binary
	}
	if got, err := os.ReadFile(r.dest); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("unexpected installed file (%d bytes): %v\n%s", len(got), err, r.out)
	}
}

func prepareDestination(t *testing.T, dest, scenario string) {
	t.Helper()
	if err := os.Mkdir(filepath.Dir(dest), 0o700); err != nil {
		t.Fatal(err)
	}
	switch scenario {
	case "directory", "link to directory":
		prepareInstallerDirectory(t, dest, scenario)
		return
	case "latest":
		return
	}
	if err := os.WriteFile(dest, []byte("previous"), 0o700); err != nil {
		t.Fatal(err)
	}
	if scenario != "move failure" {
		return
	}
	if runtime.GOOS == "windows" {
		f, err := os.Open(dest)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return
	}
	stubs := t.TempDir()
	if err := os.WriteFile(filepath.Join(stubs, "mv"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stubs+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func prepareInstallerDirectory(t *testing.T, dest, scenario string) {
	t.Helper()
	if scenario == "directory" {
		if err := os.Mkdir(dest, 0o700); err != nil {
			t.Fatal(err)
		}
	} else if err := os.Symlink(t.TempDir(), dest); err != nil {
		t.Skipf("directory links unavailable: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dest, "keep"), []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
}

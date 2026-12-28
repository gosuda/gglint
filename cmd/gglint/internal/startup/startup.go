package startup

import (
	"crypto/sha256"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
)

var Args = argsAfterVetProbes(os.Args[1:])

func argsAfterVetProbes(args []string) []string {
	if len(args) != 1 {
		return args
	}
	switch args[0] {
	case "-flags":
		reply(writeFlags())
	case "-V=full":
		name, err := os.Executable()
		if err == nil && path.Clean(name) == name {
			reply(writeVersion(name))
		}
	}
	return args
}

func reply(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "gglint:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func writeFlags() error {
	const deprecated = "no effect (deprecated)"
	flags := []struct {
		Name  string
		Bool  bool
		Usage string
	}{
		{"V", true, "print version and exit"},
		{"all", true, deprecated},
		{"c", false, "display offending line with this many lines of context"},
		{"config", false, "path of the resolved gglint configuration"},
		{"diff", true, "with -fix, don't update the files, but print a unified diff"},
		{"fix-output", false, "directory for staged automatic fixes"},
		{"flags", true, "print analyzer flags in JSON"},
		{"json", true, "emit JSON output"},
		{"source", true, deprecated},
		{"tags", false, deprecated},
		{"v", true, deprecated},
	}
	return json.MarshalWrite(os.Stdout, flags, jsontext.Multiline(true))
}

func writeVersion(name string) error {
	exe, err := os.Open(path.Clean(name))
	if err != nil {
		return err
	}
	digest := sha256.New()
	_, readErr := io.Copy(digest, exe)
	if digestErr := errors.Join(readErr, exe.Close()); digestErr != nil {
		return digestErr
	}
	_, err = fmt.Fprintf(os.Stdout, "%s version devel comments-go-here buildID=%x\n", name, digest.Sum(nil))
	return err
}

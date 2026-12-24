package cli_test

import (
	json "encoding/json/v2"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gosuda/gglint/internal/config"
)

func TestNolintKeepsUnrelatedRemappedDiagnostics(t *testing.T) {
	t.Parallel()
	const testsOff = "[run]\ntests = false\n"
	toml := onlyRulesConfig(t, config.Standard, "printf", "nolint") + testsOff
	dir := workspace(t, toml)
	src := "package a\n\nimport \"fmt\"\n\n" +
		"func logf(format string, args ...any) { fmt.Printf(format, args...) }\n\n" +
		"func Bad() {\n" +
		"//line virtual_test.go:100\n" +
		"\tlogf(\"%d\\n\", \"suppressed\") //nolint:printf // intentional\n" +
		"//line virtual_test.go:100\n" +
		"\tlogf(\"%d\\n\", \"reported\")\n}\n"
	writeFile(t, filepath.Join(dir, "a", "a.go"), src)
	writeFile(t, filepath.Join(dir, "a", "a_test.go"), "package a\nfunc fromTest() {\n//line virtual.go:200\nlogf(\"%d\\n\", \"test\")\n}\n")
	got := gglint(t, dir, "run", "-format", "json", "-mode", "basic", "./a")
	if got.code != 1 || got.stderr != configLine(testsOff) {
		t.Fatalf("bad JSON invocation: %+v", got)
	}
	var doc jsonReport
	if err := json.Unmarshal([]byte(got.stdout), &doc); err != nil {
		t.Fatal(err)
	}
	assertResult(t, gglint(t, dir, "run", "-mode", "basic", "./a"), result{
		code: 1, stderr: configLine(testsOff),
		stdout: "a/virtual_test.go:100:1: " + printfMessage("a", "reported") + " [printf]\ngglint: 1 findings in 1 files (mode basic) printf=1\n",
	})
	want := []jsonFinding{{
		Rule:    "printf",
		Path:    "a/virtual_test.go",
		Line:    100,
		Column:  1,
		Message: printfMessage("a", "reported"),
	}}
	if doc.Mode != "basic" || !slices.Equal(doc.Findings, want) {
		t.Fatalf("report %+v; want mode basic, findings %+v", doc, want)
	}
}

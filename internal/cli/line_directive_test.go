package cli_test

import (
	json "encoding/json/v2"
	"path/filepath"
	"slices"
	"strings"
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

func TestLineRemapTestsOnKeepsPhysicalSuppressionScopesDistinctAtSharedVirtualPosition(t *testing.T) {
	t.Parallel()
	toml := onlyRulesConfig(t, config.Standard, "printf", "nolint")
	dir := workspace(t, toml)
	writeFile(t, filepath.Join(dir, "a", "a.go"), "package a\n\nimport \"fmt\"\n\n"+
		"func logf(format string, args ...any) { fmt.Printf(format, args...) }\n\n"+
		"func Bad() {\n"+
		"//line shared.go:100\n"+
		"\tlogf(\"%d\\n\", \"alpha\") //nolint:printf // intentional\n"+
		"//line shared.go:200\n"+
		"\tlogf(\"%d\\n\", \"beta\")\n}\n")
	writeFile(t, filepath.Join(dir, "a", "a_test.go"), "package a\n\nfunc fromTest() {\n"+
		"//line shared.go:100\n"+
		"logf(\"%d\\n\", \"alpha\")\n"+
		"//line shared.go:200\n"+
		"logf(\"%d\\n\", \"beta\") //nolint:printf // intentional\n}\n")
	got := gglint(t, dir, "run", "-format", "json", "-mode", "basic", "./a")
	if got.code != 1 || got.stderr != configLine(toml) {
		t.Fatalf("bad JSON invocation: %+v", got)
	}
	var doc jsonReport
	if err := json.Unmarshal([]byte(got.stdout), &doc); err != nil {
		t.Fatal(err)
	}
	want := []jsonFinding{{
		Rule:    "printf",
		Path:    "a/shared.go",
		Line:    100,
		Column:  1,
		Message: printfMessage("a", "alpha"),
	}, {
		Rule:    "printf",
		Path:    "a/shared.go",
		Line:    200,
		Column:  1,
		Message: printfMessage("a", "beta"),
	}}
	if doc.Mode != "basic" || !slices.Equal(doc.Findings, want) {
		t.Fatalf("report %+v; want mode basic, findings %+v", doc, want)
	}
	assertResult(t, gglint(t, dir, "run", "-format", "agent", "-mode", "basic", "./a"), result{
		code:   1,
		stderr: configLine(toml),
		stdout: "a/shared.go:100:1: " + printfMessage("a", "alpha") + " [printf]\n" +
			"a/shared.go:200:1: " + printfMessage("a", "beta") + " [printf]\n" +
			"gglint: 2 findings in 1 files (mode basic) printf=2\n",
	})
}

func TestLineRemapOrdinaryTypecheckFollowsRunTests(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		testsOff bool
	}{
		{name: "tests off drops ordinary test file type error", testsOff: true},
		{name: "tests on keeps ordinary test file type error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			toml := onlyRulesConfig(t, config.Standard, "printf", "nolint")
			if tc.testsOff {
				toml += "[run]\ntests = false\n"
			}
			dir := workspace(t, toml)
			writeFile(t, filepath.Join(dir, "a", "a.go"), "package a\n\nfunc OK() {}\n")
			writeFile(t, filepath.Join(dir, "a", "a_test.go"), "package a\n\nfunc Broken() int {\n\treturn \"s\"\n}\n")
			if tc.testsOff {
				assertResult(t, gglint(t, dir, "run", "-format", "agent", "-mode", "basic", "./a"), result{
					code:   0,
					stderr: configLine(toml),
					stdout: "gglint: 0 findings in 0 files (mode basic)\n",
				})
				got := gglint(t, dir, "run", "-format", "json", "-mode", "basic", "./a")
				if got.code != 0 || got.stderr != configLine(toml) {
					t.Fatalf("bad JSON invocation: %+v", got)
				}
				var doc jsonReport
				if err := json.Unmarshal([]byte(got.stdout), &doc); err != nil {
					t.Fatal(err)
				}
				if doc.Mode != "basic" || len(doc.Findings) != 0 {
					t.Fatalf("report %+v; want mode basic, no findings", doc)
				}
				return
			}
			doc, _ := lintJSONStderr(t, dir, configLine(toml), "-mode", "basic", "./a")
			want := []string{at(t, dir, "typecheck", "a/a_test.go", "return")}
			if got := located(doc, func(jsonFinding) bool { return true }); !slices.Equal(got, want) {
				t.Errorf("findings %v, want %v", got, want)
			}
			agent := gglint(t, dir, "run", "-format", "agent", "-mode", "basic", "./a")
			if agent.code != 1 || agent.stderr != configLine(toml) || !strings.Contains(agent.stdout, "a/a_test.go:4:") || !strings.Contains(agent.stdout, "[typecheck]") || !strings.Contains(agent.stdout, "gglint: 1 findings in 1 files (mode basic) typecheck=1\n") {
				t.Fatalf("agent invocation: %+v", agent)
			}
		})
	}
}

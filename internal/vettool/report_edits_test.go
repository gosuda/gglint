package vettool

import (
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/tools/go/analysis"

	"github.com/gosuda/gglint/internal/analyzers/gofumpt"
	"github.com/gosuda/gglint/internal/config"
	"github.com/gosuda/gglint/internal/rules"
)

const reportEditsFilename = "/work/p/a.go"

func TestReportEditsCompactWholeFileFix(t *testing.T) {
	t.Parallel()
	before := "const Before = \"" + strings.Repeat("café", 200) + "\"\n\n"
	after := "\nconst After = \"" + strings.Repeat("界", 200) + "\"\n"
	blankBad := "func Bad() int {\n\n\treturn 1\n}\n"
	blankGood := "func Bad() int {\n\treturn 1\n}\n"
	tabBad := "func Bad() int {\nreturn 1\n}\n"
	unicodeBad := "func Bad() string {\n\n\treturn \"café界\"\n}\n"
	unicodeGood := "func Bad() string {\n\treturn \"café界\"\n}\n"
	cases := []struct {
		name              string
		before, bad, good string
		after             string
		remap, fix        bool
	}{
		{name: "change between padding", before: before, bad: blankBad, good: blankGood, after: after},
		{name: "change before padding", bad: blankBad, good: blankGood, after: after},
		{name: "change after padding", before: before, bad: blankBad, good: blankGood},
		{name: "unicode between padding", before: before, bad: unicodeBad, good: unicodeGood, after: after},
		{name: "tab insertion between padding", before: before, bad: tabBad, good: blankGood, after: after},
		{name: "replacement between padding", before: before, bad: "var X=1\n", good: "var X = 1\n", after: after},
		{name: "line remap", before: before + "//line /work/p/other.go:100\n", bad: blankBad, good: blankGood, after: after, remap: true},
		{name: "fix mode keeps whole span", before: before, bad: blankBad, good: blankGood, after: after, fix: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := "package p\n\n" + tc.before + tc.bad + tc.after
			want := "package p\n\n" + tc.before + tc.good + tc.after
			e, _ := refusedEngine(t, tc.fix)
			var got []analysis.Diagnostic
			pass := newPass(t, reportEditsFilename, src, func(d analysis.Diagnostic) { got = append(got, d) })
			rule := rules.Rule{
				Name:    "gofumpt",
				Reports: rules.ReportWithFix,
				Build: func(config.Config) []*analysis.Analyzer {
					return []*analysis.Analyzer{gofumpt.Analyzer}
				},
			}
			for _, a := range e.analyzers([]rules.Rule{rule}, false) {
				if _, err := a.Run(pass); err != nil {
					t.Fatalf("run %s: %v", a.Name, err)
				}
			}
			if len(got) != 1 || len(got[0].SuggestedFixes) != 1 || len(got[0].SuggestedFixes[0].TextEdits) != 1 {
				t.Fatalf("findings = %+v, want one finding with one fix edit", got)
			}
			edit := got[0].SuggestedFixes[0].TextEdits[0]
			if repaired := reconstructedSource(t, pass, src, edit); repaired != want {
				t.Errorf("repaired source differs from expected corrected source")
			}
			if tc.fix {
				if edit.Pos != pass.Files[0].FileStart || edit.End != pass.Files[0].FileEnd {
					t.Errorf("fix span = %v..%v, want whole file", edit.Pos, edit.End)
				}
			} else if !tc.remap && len(edit.NewText) > 256 {
				t.Errorf("replacement = %d bytes, want at most 256", len(edit.NewText))
			}
		})
	}
}

func TestReportEditsPreserveUTF8(t *testing.T) {
	t.Parallel()
	src := "package p\n\nconst S = \"éabc\"\n"
	want := "package p\n\nconst S = \"©abc\"\n"
	probe := &analysis.Analyzer{
		Name: "probe",
		Doc:  "probe reports a whole-file replacement",
		Run: func(pass *analysis.Pass) (any, error) {
			file := pass.Files[0]
			pass.Report(analysis.Diagnostic{
				Pos:     file.FileStart,
				End:     file.FileEnd,
				Message: "replace é with ©",
				SuggestedFixes: []analysis.SuggestedFix{{
					Message: "replace é with ©",
					TextEdits: []analysis.TextEdit{{
						Pos:     file.FileStart,
						End:     file.FileEnd,
						NewText: []byte(want),
					}},
				}},
			})
			return nil, nil
		},
	}
	e := newTestEngine(t, config.Config{Mode: config.Standard})
	var got []analysis.Diagnostic
	pass := newPass(t, reportEditsFilename, src, func(d analysis.Diagnostic) { got = append(got, d) })
	e.filterReports(probe, rules.Rule{Name: "probe", Reports: rules.ReportWithFix}, "")
	if _, err := probe.Run(pass); err != nil {
		t.Fatalf("run probe: %v", err)
	}
	if len(got) != 1 || len(got[0].SuggestedFixes) != 1 || len(got[0].SuggestedFixes[0].TextEdits) != 1 {
		t.Fatalf("findings = %+v, want one finding with one fix edit", got)
	}
	edit := got[0].SuggestedFixes[0].TextEdits[0]
	if !utf8.Valid(edit.NewText) {
		t.Errorf("replacement is not valid UTF-8: %q", edit.NewText)
	}
	if repaired := reconstructedSource(t, pass, src, edit); repaired != want {
		t.Errorf("repaired source = %q, want %q", repaired, want)
	}
}

func reconstructedSource(t *testing.T, pass *analysis.Pass, src string, edit analysis.TextEdit) string {
	t.Helper()
	if name := pass.Fset.Position(edit.Pos).Filename; name != reportEditsFilename {
		t.Errorf("adjusted edit filename = %q, want %q", name, reportEditsFilename)
	}
	start := pass.Fset.PositionFor(edit.Pos, false)
	end := pass.Fset.PositionFor(edit.End, false)
	if start.Filename != reportEditsFilename || end.Filename != reportEditsFilename || start.Offset < 0 || end.Offset < start.Offset || end.Offset > len(src) {
		t.Fatalf("edit offsets %d..%d in %q..%q, want within %q of %d bytes", start.Offset, end.Offset, start.Filename, end.Filename, reportEditsFilename, len(src))
	}
	return src[:start.Offset] + string(edit.NewText) + src[end.Offset:]
}

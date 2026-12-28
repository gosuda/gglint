package report_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/gglint/internal/config"
	"github.com/gosuda/gglint/internal/finding"
	"github.com/gosuda/gglint/internal/report"
)

func permCloneFindings(fs []finding.Finding) []finding.Finding {
	out := make([]finding.Finding, len(fs))
	for i, f := range fs {
		f.Fixes = slices.Clone(f.Fixes)
		f.Related = slices.Clone(f.Related)
		out[i] = f
	}
	return out
}

func permPrepareFindings(t *testing.T, fs []finding.Finding) []finding.Finding {
	t.Helper()
	snapshot := permCloneFindings(fs)
	out, err := finding.Prepare(t.Context(), fs, finding.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fs, snapshot) {
		t.Fatalf("Prepare mutated its input:\n got %#v\nwant %#v", fs, snapshot)
	}
	return out
}

func permPermutations(n int) [][]int {
	rest := make([]int, n)
	for i := range rest {
		rest[i] = i
	}
	var out [][]int
	var extend func(prefix, remaining []int)
	extend = func(prefix, remaining []int) {
		if len(remaining) == 0 {
			out = append(out, slices.Clone(prefix))
			return
		}
		for i := range remaining {
			next := append(slices.Clone(remaining[:i]), remaining[i+1:]...)
			extend(append(slices.Clone(prefix), remaining[i]), next)
		}
	}
	extend(nil, rest)
	return out
}

func permOrder(fs []finding.Finding, order []int) []finding.Finding {
	out := make([]finding.Finding, len(order))
	for i, index := range order {
		out[i] = fs[index]
	}
	return permCloneFindings(out)
}

func permJSONFindings(t *testing.T, fs []finding.Finding) []map[string]any {
	t.Helper()
	doc := decode(t, render(t, report.FormatJSON, config.Standard, "", fs))
	raw, ok := doc["findings"].([]any)
	if !ok {
		t.Fatalf("findings = %#v, want an array", doc["findings"])
	}
	out := make([]map[string]any, 0, len(raw))
	for _, entry := range raw {
		object, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("finding = %#v, want an object", entry)
		}
		out = append(out, object)
	}
	return out
}

func permJSONFinding(t *testing.T, fs []finding.Finding, message string) map[string]any {
	t.Helper()
	var found map[string]any
	for _, f := range permJSONFindings(t, fs) {
		if f["message"] == message {
			if found != nil {
				t.Fatalf("more than one finding with message %q", message)
			}
			found = f
		}
	}
	if found == nil {
		t.Fatalf("no finding with message %q in %v", message, fs)
	}
	return found
}

func TestPrepareAndReportPermutationsPreserveMergedDuplicateDetails(t *testing.T) {
	t.Parallel()
	base := finding.Finding{Rule: "r", Message: "m", Pos: pos("a.go", 3, 0)}
	twin := finding.Finding{
		Rule: "r", Message: "m", Pos: pos("a.go", 3, 1), End: pos("a.go", 3, 5),
		Fixes: []string{"z fix", "a fix"}, Fixable: true,
		Related: []finding.Related{
			{Position: pos("c.go", 2, 3), Message: "there"},
			{Position: pos("b.go", 1, 0), Message: "here"},
		},
	}
	other := finding.Finding{
		Rule: "r", Message: "m", Pos: pos("a.go", 3, 0), End: pos("a.go", 3, 9),
		Fixes: []string{"a fix"},
		Related: []finding.Related{
			{Position: pos("b.go", 1, 1), Message: "here"},
			{Position: pos("b.go", 1, 1), Message: "also here"},
		},
	}
	control := finding.Finding{Rule: "r", Message: "control", Pos: pos("a.go", 3, 1)}
	variants := []finding.Finding{base, twin, other, control}
	want := []finding.Finding{control, {
		Rule: "r", Message: "m", Pos: pos("a.go", 3, 1), End: pos("a.go", 3, 9),
		Fixable: true, Fixes: []string{"a fix", "z fix"},
		Related: []finding.Related{
			{Position: pos("b.go", 1, 1), Message: "also here"},
			{Position: pos("b.go", 1, 1), Message: "here"},
			{Position: pos("c.go", 2, 3), Message: "there"},
		},
	}}
	references := map[string]string{}
	for _, order := range permPermutations(len(variants)) {
		input := permOrder(variants, order)
		snapshot := permCloneFindings(input)
		prepared := permPrepareFindings(t, input)
		if !reflect.DeepEqual(prepared, want) {
			t.Fatalf("order %v: merged = %+v, want %+v", order, prepared, want)
		}
		for _, format := range []string{report.FormatJSON, report.FormatText, report.FormatAgent} {
			got := render(t, format, config.Standard, "", prepared)
			if reference, ok := references[format]; ok && got != reference {
				t.Fatalf("order %v: %s output differs across permutations:\n%q\nwant:\n%q", order, format, got, reference)
			}
			references[format] = got
		}
		if !reflect.DeepEqual(input, snapshot) || !reflect.DeepEqual(prepared, want) {
			t.Fatalf("order %v: rendering mutated findings: input %+v, prepared %+v", order, input, prepared)
		}
	}
	checkMergedJSON(t, references[report.FormatJSON])
	checkMergedText(t, references)
}

func checkMergedJSON(t *testing.T, output string) {
	t.Helper()
	findings, ok := decode(t, output)["findings"].([]any)
	if !ok || len(findings) != 2 {
		t.Fatalf("JSON findings = %#v, want control and merged finding", findings)
	}
	control, ok := findings[0].(map[string]any)
	if !ok || control["message"] != "control" || control["column"] != float64(1) {
		t.Fatalf("JSON control = %#v, want control in column 1", findings[0])
	}
	want := map[string]any{
		"rule": "r", "message": "m", "path": "a.go", "line": float64(3), "column": float64(1),
		"end_line": float64(3), "end_column": float64(9),
		"fixable": true, "fixes": []any{"a fix", "z fix"},
		"related": []any{
			map[string]any{"path": "b.go", "line": float64(1), "column": float64(1), "message": "also here"},
			map[string]any{"path": "b.go", "line": float64(1), "column": float64(1), "message": "here"},
			map[string]any{"path": "c.go", "line": float64(2), "column": float64(3), "message": "there"},
		},
	}
	merged, ok := findings[1].(map[string]any)
	if !ok {
		t.Fatalf("JSON finding = %#v, want an object", findings[1])
	}
	for key, value := range want {
		if !reflect.DeepEqual(merged[key], value) {
			t.Fatalf("JSON %s = %#v, want %#v", key, merged[key], value)
		}
	}
}

func checkMergedText(t *testing.T, references map[string]string) {
	t.Helper()
	for _, format := range []string{report.FormatText, report.FormatAgent} {
		out := references[format]
		for _, marker := range []string{"a.go:3:1: m [r]", "fix: a fix", "fix: z fix", "related: b.go:1:1: here", "related: b.go:1:1: also here", "related: c.go:2:3: there", "a.go:3:1: control [r]"} {
			if count := strings.Count(out, marker); count != 1 {
				t.Fatalf("%s output contains %q %d times, want once:\n%s", format, marker, count, out)
			}
		}
		if count := strings.Count(out, "related: "); count != 3 {
			t.Fatalf("%s output has %d related details, want 3:\n%s", format, count, out)
		}
	}
	if got := references[report.FormatAgent]; !strings.Contains(got, "gglint: 2 findings in 1 files") {
		t.Fatalf("agent summary does not count the merged duplicate and control once each:\n%s", got)
	}
}

func TestPrepareAndReportPermutationsKeepDistinctIdentityControlsSeparate(t *testing.T) {
	t.Parallel()
	base := finding.Finding{Rule: "a", Message: "m", Pos: pos("a.go", 3, 1)}
	cases := []struct {
		name   string
		mutate func(*finding.Finding)
		want   int
	}{
		{"rule differs", func(f *finding.Finding) { f.Rule = "b" }, 2},
		{"check differs", func(f *finding.Finding) { f.Check = "c" }, 2},
		{"path differs", func(f *finding.Finding) { f.Pos.Path = "b.go" }, 2},
		{"line differs", func(f *finding.Finding) { f.Pos.Line = 4 }, 2},
		{"column differs", func(f *finding.Finding) { f.Pos.Column = 3 }, 2},
		{"message differs", func(f *finding.Finding) { f.Message = "n" }, 2},
		{"missing column normalizes to the same group", func(f *finding.Finding) { f.Pos.Column = 0 }, 1},
		{"only end fixes and related differ", func(f *finding.Finding) {
			f.End = pos("a.go", 3, 9)
			f.Fixes, f.Fixable = []string{"fix"}, true
			f.Related = []finding.Related{{Position: pos("b.go", 1, 1), Message: "r"}}
		}, 1},
	}
	formats := []string{report.FormatJSON, report.FormatText, report.FormatAgent}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			twin := base
			c.mutate(&twin)
			references := map[string]string{}
			orders := [][]finding.Finding{{base, twin}, {twin, base}}
			for i, input := range orders {
				prepared := permPrepareFindings(t, permCloneFindings(input))
				if len(prepared) != c.want {
					t.Fatalf("order %d: prepared %d findings, want %d", i, len(prepared), c.want)
				}
				if got := len(permJSONFindings(t, prepared)); got != c.want {
					t.Fatalf("order %d: json carries %d findings, want %d", i, got, c.want)
				}
				for _, format := range formats {
					got := render(t, format, config.Standard, "", prepared)
					if reference, ok := references[format]; ok && got != reference {
						t.Fatalf("order %d: %s output differs across orders:\n%q\nwant:\n%q", i, format, got, reference)
					}
					references[format] = got
				}
			}
		})
	}
}

func TestPrepareAndReportPermutationsChooseFurthestPopulatedEnd(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		first  finding.Position
		second finding.Position
		want   finding.Position
	}{
		{"zero end loses to a populated end", finding.Position{}, pos("a.go", 3, 9), pos("a.go", 3, 9)},
		{"later column wins on the same line", pos("a.go", 3, 5), pos("a.go", 3, 9), pos("a.go", 3, 9)},
		{"later line wins over column", pos("a.go", 3, 99), pos("a.go", 9, 1), pos("a.go", 9, 1)},
		{"path wins over line and column", pos("a.go", 99, 99), pos("b.go", 1, 1), pos("b.go", 1, 1)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			first := finding.Finding{Rule: "r", Message: "m", Pos: pos("a.go", 3, 1), End: c.first}
			second := finding.Finding{Rule: "r", Message: "m", Pos: pos("a.go", 3, 1), End: c.second}
			references := map[string]string{}
			for i, input := range [][]finding.Finding{{first, second}, {second, first}} {
				prepared := permPrepareFindings(t, permCloneFindings(input))
				if len(prepared) != 1 {
					t.Fatalf("order %d: prepared %d findings, want one merged duplicate", i, len(prepared))
				}
				if prepared[0].End != c.want {
					t.Fatalf("order %d: end = %+v, want %+v", i, prepared[0].End, c.want)
				}
				merged := permJSONFinding(t, prepared, "m")
				if merged["end_line"] != float64(c.want.Line) || merged["end_column"] != float64(c.want.Column) {
					t.Fatalf("order %d: json end = %v:%v, want %d:%d", i, merged["end_line"], merged["end_column"], c.want.Line, c.want.Column)
				}
				got := render(t, report.FormatJSON, config.Standard, "", prepared)
				if reference, ok := references[report.FormatJSON]; ok && got != reference {
					t.Fatalf("order %d: json output differs across orders:\n%q\nwant:\n%q", i, got, reference)
				}
				references[report.FormatJSON] = got
			}
		})
	}
}

func TestPrepareAndReportPermutationsRetainFixableWithoutMessage(t *testing.T) {
	t.Parallel()
	plain := finding.Finding{Rule: "r", Message: "m", Pos: pos("a.go", 1, 1)}
	editOnly := finding.Finding{Rule: "r", Message: "m", Pos: pos("a.go", 1, 0), Fixes: []string{""}, Fixable: true}
	references := map[string]string{}
	var prepared []finding.Finding
	for i, input := range [][]finding.Finding{{plain, editOnly}, {editOnly, plain}} {
		prepared = permPrepareFindings(t, permCloneFindings(input))
		if len(prepared) != 1 || !prepared[0].Fixable {
			t.Fatalf("order %d: prepared = %+v, want one fixable merged finding", i, prepared)
		}
		for _, format := range []string{report.FormatText, report.FormatAgent} {
			got := render(t, format, config.Standard, "", prepared)
			if count := strings.Count(got, "fix: available"); count != 1 {
				t.Fatalf("order %d: %s output has fix-available %d times, want once:\n%s", i, format, count, got)
			}
			if reference, ok := references[format]; ok && got != reference {
				t.Fatalf("order %d: %s output differs across orders:\n%q\nwant:\n%q", i, format, got, reference)
			}
			references[format] = got
		}
	}
	merged := permJSONFinding(t, prepared, "m")
	if merged["fixable"] != true {
		t.Fatalf("json fixable = %v, want true", merged["fixable"])
	}
	if _, present := merged["fixes"]; present {
		t.Fatalf("json fixes = %#v, want absent for a message-less fix", merged["fixes"])
	}
}

package vettool

import (
	"slices"
	"testing"

	"golang.org/x/tools/go/analysis"

	"github.com/gosuda/gglint/internal/config"
	"github.com/gosuda/gglint/internal/rules"
)

func TestNolintRespectsChecksSelectedByMode(t *testing.T) {
	t.Parallel()
	const token = "staticcheck:SA1019"
	const unused = "unused nolint directive for "
	for _, tc := range []struct {
		name     string
		mode     config.Mode
		tokens   string
		disable  []string
		matching bool
		want     []string
	}{
		{"inactive", config.Basic, token, nil, false, nil},
		{"standard matching", config.Standard, token, nil, true, nil},
		{"strict matching", config.Strict, token, nil, true, nil},
		{"standard stale", config.Standard, token, nil, false, []string{unused + token}},
		{"strict stale", config.Strict, token, nil, false, []string{unused + token}},
		{"mixed inactive", config.Basic, token + ",printf", nil, false, nil},
		{"mixed active", config.Standard, token + ",printf", nil, true, []string{unused + "printf"}},
		{"parent disabled", config.Standard, token, []string{"staticcheck"}, false, nil},
		{"moved", config.Basic, "staticcheck:S1005", nil, false, []string{unused + "staticcheck:S1005"}},
		{"typo", config.Basic, "staticcheck:SA10199", nil, false, []string{unused + "staticcheck:SA10199"}},
		{"forbidden", config.Basic, token + ",typecheck", nil, false, []string{"typecheck findings cannot be suppressed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEngine(t, config.Config{Mode: tc.mode, Disable: tc.disable})
			src := "package p\nvar X = 1 //nolint:" + tc.tokens + " // compatibility\n"
			var got []string
			pass := newPass(t, "/work/p/a.go", src, func(d analysis.Diagnostic) { got = append(got, d.Message) })
			if tc.matching {
				d := analysis.Diagnostic{Pos: pass.Files[0].Decls[0].Pos(), Message: "deprecated"}
				if e.keep(pass, rules.Rule{Name: "staticcheck"}, "SA1019", d) {
					t.Fatal("deprecation finding was not suppressed")
				}
			}
			if _, err := e.nolintAnalyzer(nil).Run(pass); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("nolint reported %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNolintTypecheckTokenDoesNotHideUnusedTokens(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		directive string
		want      []string
	}{
		{
			name:      "typecheck beside an unused selected rule",
			directive: "//nolint:typecheck,printf // reason",
			want:      []string{"typecheck findings cannot be suppressed", "unused nolint directive for printf"},
		},
		{
			name:      "typecheck alone",
			directive: "//nolint:typecheck // reason",
			want:      []string{"typecheck findings cannot be suppressed"},
		},
		{
			name:      "unused selected rule alone",
			directive: "//nolint:printf // reason",
			want:      []string{"unused nolint directive for printf"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEngine(t, config.Config{Mode: config.Standard})
			var got []string
			src := "package p\n\nvar X = 1 " + tc.directive + "\n"
			pass := newPass(t, "/work/p/a.go", src, func(d analysis.Diagnostic) { got = append(got, d.Message) })
			if _, err := e.nolintAnalyzer(nil).Run(pass); err != nil {
				t.Fatalf("run nolint: %v", err)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("nolint reported %q, want %q", got, tc.want)
			}
		})
	}
}

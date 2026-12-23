package finding_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/gglint/internal/finding"
)

func TestDiffUsesWorkTreePathsAndExactLines(t *testing.T) {
	t.Chdir(t.TempDir())
	const old = "package p\n\nvar value = 1"
	const changed = "package p\n\nvar value = 2"
	repo := committedRepo(t, map[string]string{
		"a/p.go": old, "b/source file.go": old + "\n", "café/p.go": old,
		"b/old name.go": fiveLines,
	})
	sub := filepath.Join(repo, "a")
	git(t, repo, "mv", "b/old name.go", "b/new name.go")
	writeFile(t, filepath.Join(repo, "a", "p.go"), changed+"\n")
	writeFile(t, filepath.Join(repo, "b", "source file.go"), changed)
	writeFile(t, filepath.Join(repo, "café", "p.go"), changed)
	writeFile(t, filepath.Join(repo, "b", "new name.go"), strings.Replace(fiveLines, "one = 1", "one = 11", 1))
	writeFile(t, filepath.Join(repo, "b", "new café.go"), changed)
	var in []finding.Finding
	for _, path := range []string{"a/p.go", "b/source file.go", "café/p.go", "b/new name.go", "b/new café.go"} {
		for _, line := range []int{2, 3, 4} {
			if path == "b/new café.go" && line != 3 {
				continue
			}
			in = append(in, finding.Finding{Rule: "r", Pos: at(filepath.Join(repo, path), line, 1)})
		}
	}
	in = append(in, finding.Finding{Rule: finding.TypecheckRule, Pos: at(filepath.Join(sub, "p.go"), 2, 1)})
	for _, quote := range []string{"true", "false"} {
		git(t, repo, "config", "core.quotePath", quote)
		for _, wd := range []string{repo, sub} {
			got := keys(process(t, in, finding.Options{WorkDir: wd, NewFromRev: "HEAD"}))
			want := []string{"a/p.go:2:1 typecheck ", "a/p.go:3:1 r ", "b/new café.go:3:1 r ", "b/new name.go:3:1 r ", "b/source file.go:3:1 r ", "café/p.go:3:1 r "}
			if wd == sub {
				want = []string{"../b/new café.go:3:1 r ", "../b/new name.go:3:1 r ", "../b/source file.go:3:1 r ", "../café/p.go:3:1 r ", "p.go:2:1 typecheck ", "p.go:3:1 r "}
			}
			if !slices.Equal(got, want) {
				t.Errorf("quotePath=%s wd=%s: %q, want %q", quote, wd, got, want)
			}
		}
	}
}

func TestDiffIgnoresLineLengthAndHunkContents(t *testing.T) {
	t.Chdir(t.TempDir())
	original := "first\n" + strings.Repeat("x", 5000) + "\nthird\nfourth\n"
	repo := committedRepo(t, map[string]string{"p.go": original})
	path := filepath.Join(repo, "p.go")
	for _, size := range []int{1, 4094, 4095, 4096, 5000, 100000} {
		writeFile(t, path, "first\n"+strings.Repeat("y", size)+"\nthird\n++ b/wrong.go\n")
		var in []finding.Finding
		for line := 1; line <= 5; line++ {
			in = append(in, finding.Finding{Rule: "r", Pos: at(path, line, 1)})
		}
		got := keys(process(t, in, finding.Options{WorkDir: repo, NewFromRev: "HEAD"}))
		if want := []string{"p.go:2:1 r ", "p.go:4:1 r "}; !slices.Equal(got, want) {
			t.Errorf("size %d: got %q, want %q", size, got, want)
		}
	}
}

func TestDiffSkipsOutsideAnalyzerPaths(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := committedRepo(t, map[string]string{"p.go": fiveLines})
	in := []finding.Finding{{Rule: "r", Pos: at(filepath.Join(repo, "..", "p.go"), 1, 1)}}
	opts := finding.Options{WorkDir: repo, NewFromRev: "HEAD", AnalyzersFiltered: true}
	if got := process(t, in, opts); len(got) != 0 {
		t.Fatalf("kept outside analyzer finding: %v", got)
	}
	in[0].Rule = finding.TypecheckRule
	if got := process(t, in, opts); len(got) != 1 {
		t.Fatalf("lost typecheck: %v", got)
	}
}

func TestResolveRevisionPinsTreeBeforeEdits(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := committedRepo(t, map[string]string{"p.go": fiveLines})
	for _, rev := range []string{"-bad", "no-such-rev"} {
		if _, err := finding.ResolveRevision(t.Context(), repo, rev); err == nil || !strings.HasPrefix(err.Error(), "diff: ") {
			t.Fatalf("revision %q: got %v", rev, err)
		}
	}
	rev, err := finding.ResolveRevision(t.Context(), repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(repo, "p.go")
	writeFile(t, file, strings.Replace(fiveLines, "one = 1", "one = 11", 1))
	git(t, repo, "commit", "-qam", "move HEAD")
	in := []finding.Finding{{Pos: at(file, 3, 1), Rule: "r"}}
	if got := process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev}); len(got) != 1 {
		t.Fatalf("lost change against pinned revision: %v", got)
	}
}

func TestDiffKeepsCheckoutSpelling(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := committedRepo(t, map[string]string{"a/p.go": fiveLines, "b/p.go": fiveLines})
	link := filepath.Join(t.TempDir(), "checkout")
	if err := os.Symlink(repo, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	path := filepath.Join(link, "b", "p.go")
	writeFile(t, path, strings.Replace(fiveLines, "one = 1", "one = 11", 1))
	in := []finding.Finding{{Pos: at(path, 3, 1), Rule: "r"}}
	got := keys(process(t, in, finding.Options{WorkDir: filepath.Join(link, "a"), NewFromRev: "HEAD"}))
	if !slices.Equal(got, []string{"../b/p.go:3:1 r "}) {
		t.Fatalf("unexpected sibling: %v", got)
	}
}

func TestDiffIgnoresGitDiffOptions(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GIT_DIFF_OPTS", "--unified=3")
	repo := committedRepo(t, map[string]string{"p.go": fiveLines})
	path := filepath.Join(repo, "p.go")
	writeFile(t, path, strings.Replace(fiveLines, "one = 1", "one = 11", 1))
	var in []finding.Finding
	for line := 1; line <= 5; line++ {
		in = append(in, finding.Finding{Rule: "r", Pos: at(path, line, 1)})
	}
	got := keys(process(t, in, finding.Options{WorkDir: repo, NewFromRev: "HEAD"}))
	if want := []string{"p.go:3:1 r "}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestNewFromRevAcceptsDiffComparisonsWithoutFix(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := committedRepo(t, map[string]string{"p.go": fiveLines})
	git(t, repo, "branch", "main")
	for _, rev := range []string{"main...HEAD", ":/base"} {
		in := []finding.Finding{{Rule: "r", Pos: at(filepath.Join(repo, "p.go"), 3, 1)}}
		if got := process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev}); len(got) != 0 {
			t.Fatalf("revision %q kept %v, want no findings in an empty diff", rev, got)
		}
	}
}

func TestResolveRevisionAcceptsCommitMessageSelector(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := committedRepo(t, map[string]string{"p.go": fiveLines})
	if _, err := finding.ResolveRevision(t.Context(), repo, ":/base"); err != nil {
		t.Fatal(err)
	}
	if _, err := finding.ResolveRevision(t.Context(), repo, "HEAD...HEAD"); err != nil {
		t.Fatalf("reject pinned endpoints for a range: %v", err)
	}
}

func TestDiffUsesPhysicalPositionForRemappedFinding(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := committedRepo(t, map[string]string{"p.go": fiveLines})
	path := filepath.Join(repo, "p.go")
	writeFile(t, path, strings.Replace(fiveLines, "one = 1", "one = 11", 1))
	in := []finding.Finding{{
		Rule:        "r",
		Pos:         at(filepath.Join(t.TempDir(), "virtual.go"), 100, 1),
		PhysicalPos: at(path, 3, 1),
	}}
	if got := process(t, in, finding.Options{WorkDir: repo, NewFromRev: "HEAD", AnalyzersFiltered: true}); len(got) != 1 {
		t.Fatalf("lost remapped finding on a changed physical line: %v", got)
	}
}

func TestRangeUsesPostEditLineCoordinates(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := committedRepo(t, map[string]string{"p.go": fiveLines})
	path := filepath.Join(repo, "p.go")
	changed := strings.Replace(fiveLines, "var two = 2", "var two = 22", 1)
	writeFile(t, path, changed)
	git(t, repo, "commit", "-qam", "change")
	rev, err := finding.ResolveRevision(t.Context(), repo, "HEAD~1..HEAD")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "\n"+changed)
	in := []finding.Finding{{Rule: "r", Pos: at(path, 5, 1)}}
	if got := process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev}); len(got) != 1 {
		t.Fatalf("lost shifted range diagnostic: %v", got)
	}
}

func TestTwoDotRangeKeepsContentJoinedIntoShorterReplacement(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tlogf(\n\t\t\"value: %d\",\n\t\tvalue,\n\t)\n}\n"
	right := strings.Replace(base, "\t\t\"value: %d\",", "\t\t\"value: %d\", bad,", 1)
	repo := committedRepo(t, map[string]string{"p.go": base})
	path := filepath.Join(repo, "p.go")
	writeFile(t, path, right)
	git(t, repo, "commit", "-qam", "select format argument")
	joined := "package p\n\nfunc f() {\n\tlogf(\"value: %d\", bad, value)\n}\n"
	writeFile(t, path, joined)
	rev, err := finding.ResolveRevision(t.Context(), repo, "HEAD~1..HEAD")
	if err != nil {
		t.Fatal(err)
	}
	in := []finding.Finding{{Rule: "r", Pos: at(path, 4, 1)}}
	if got := process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev}); len(got) != 1 {
		t.Fatalf("lost joined replacement diagnostic: %v", got)
	}
}

func TestTwoDotRangeDropsContentDeletedFromShorterReplacement(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tlogf(\n\t\t\"value: %d\",\n\t\tvalue,\n\t)\n}\n"
	right := strings.Replace(base, "\t\t\"value: %d\",", "\t\t\"value: %d\", bad,", 1)
	repo := committedRepo(t, map[string]string{"p.go": base})
	path := filepath.Join(repo, "p.go")
	writeFile(t, path, right)
	git(t, repo, "commit", "-qam", "select format argument")
	writeFile(t, path, "package p\n\nfunc f() {\n\tlogf(value)\n}\n")
	rev, err := finding.ResolveRevision(t.Context(), repo, "HEAD~1..HEAD")
	if err != nil {
		t.Fatal(err)
	}
	in := []finding.Finding{{Rule: "r", Pos: at(path, 4, 1)}}
	if got := process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev}); len(got) != 0 {
		t.Fatalf("kept deleted replacement diagnostic: %v", got)
	}
}

func TestTwoDotRangeDropsIdentifierPrefixInShorterReplacement(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tlogf(\n\t\t\"value: %d\",\n\t\tvalue,\n\t)\n}\n"
	right := strings.Replace(base, "\t\t\"value: %d\",", "\t\t\"value: %d\", bad,", 1)
	repo := committedRepo(t, map[string]string{"p.go": base})
	path := filepath.Join(repo, "p.go")
	writeFile(t, path, right)
	git(t, repo, "commit", "-qam", "select format argument")
	writeFile(t, path, "package p\n\nfunc f() {\n\tlogf(\"value: %d\", badValue, value)\n}\n")
	rev, err := finding.ResolveRevision(t.Context(), repo, "HEAD~1..HEAD")
	if err != nil {
		t.Fatal(err)
	}
	in := []finding.Finding{{Rule: "r", Pos: at(path, 4, 1)}}
	if got := process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev}); len(got) != 0 {
		t.Fatalf("kept diagnostic for a different identifier: %v", got)
	}
}

func shortenedReplacementFindings(t *testing.T, base, right, joined string) []finding.Finding {
	t.Helper()
	return shortenedReplacementFindingsAtLine(t, base, right, joined, 4)
}

func shortenedReplacementFindingsAtLine(t *testing.T, base, right, joined string, line int) []finding.Finding {
	t.Helper()
	repo := committedRepo(t, map[string]string{"p.go": base})
	path := filepath.Join(repo, "p.go")
	writeFile(t, path, right)
	git(t, repo, "commit", "-qam", "select replacement line")
	writeFile(t, path, joined)
	rev, err := finding.ResolveRevision(t.Context(), repo, "HEAD~1..HEAD")
	if err != nil {
		t.Fatal(err)
	}
	in := []finding.Finding{{Rule: "r", Pos: at(path, line, 1)}}
	return process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev})
}

func TestTwoDotRangeKeepsCompactedStatement(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tregister(func() {\n\t\tprintln(1)\n\t\tpanic(\"ready\")\n\t})\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tregister(func() { println(1); panic(\"TODO\") })\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 1 {
		t.Fatalf("lost compacted statement diagnostic: %v", got)
	}
}

func TestTwoDotRangeKeepsMovedComment(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tprintln(1)\n}\n"
	right := strings.Replace(base, "\tprintln(1)\n", "\tprintln(1)\n\t// TODO: finish the parser\n", 1)
	joined := strings.Replace(base, "\tprintln(1)\n", "\tprintln(1) // TODO: finish the parser\n", 1)
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 1 {
		t.Fatalf("lost moved comment diagnostic: %v", got)
	}
	deleted := base
	if got := shortenedReplacementFindings(t, base, right, deleted); len(got) != 0 {
		t.Fatalf("kept deleted comment diagnostic: %v", got)
	}
}

func TestTwoDotRangeKeepsJoinedRawString(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tpanic(`\nLater\n`)\n}\n"
	right := strings.Replace(base, "Later", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tpanic(`TODO`)\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 1 {
		t.Fatalf("lost joined raw-string diagnostic: %v", got)
	}
}

func TestTwoDotRangeDropsNoncontiguousTokenMatch(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tprintln(\n\t\tx,\n\t)\n}\n"
	right := strings.Replace(base, "\t\tx,", "\t\tx + y,", 1)
	joined := "package p\n\nfunc f() {\n\tprintln(x + 1, y) // TODO: revisit output\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 0 {
		t.Fatalf("kept diagnostic for split token sequence: %v", got)
	}
}

func TestTwoDotRangeKeepsCompactedStatementWithInterveningComment(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tregister(func() {\n\t\tprintln(1)\n\t\tpanic(\"ready\")\n\t})\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tregister(func() { println(1); panic(/* fallback */ \"TODO\") })\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 1 {
		t.Fatalf("lost compacted diagnostic across an intervening comment: %v", got)
	}
}

func TestTwoDotRangeDropsTrailingCommentDeletedFromCompactedStatement(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tprintln(\n\t\t1,\n\t)\n}\n"
	right := strings.Replace(base, "\t\t1,\n", "\t\t1, // TODO: fix the parser\n", 1)
	joined := "package p\n\nfunc f() {\n\tprintln(1)\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 0 {
		t.Fatalf("kept diagnostic whose trailing comment was deleted: %v", got)
	}
}

func TestTwoDotRangeDropsStatementQuotedInRawString(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tprintln(\n\t\t\"before\",\n\t)\n\tpanic(\"ready\")\n\tprintln(\n\t\t\"after\",\n\t)\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tprintln(\"before\")\n\tprintln(`panic(\"TODO\")`)\n\tprintln(\"after\")\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 5); len(got) != 0 {
		t.Fatalf("kept diagnostic for a statement merely quoted in a raw string: %v", got)
	}
}

func TestTwoDotRangeKeepsJoinedInteriorRawStringLine(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tpanic(`\nbefore\nx\nafter\n`)\n}\n"
	right := strings.Replace(base, "\nx\n", "\nx + y\n", 1)
	joined := "package p\n\nfunc f() {\n\tpanic(`\nbefore x + y after\n`)\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 5); len(got) != 1 {
		t.Fatalf("lost joined interior raw-string diagnostic: %v", got)
	}
}

func TestTwoDotRangeDropsRawStringTextReusedAsCode(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tprintln(`\npanic(\"ready\")\n`)\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tpanic(\"TODO\")\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 0 {
		t.Fatalf("kept diagnostic for raw-string text reused as code: %v", got)
	}
}

func TestTwoDotRangeDropsUnicodeIdentifierPrefixInRawString(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tpanic(`\nLater\n`)\n}\n"
	right := strings.Replace(base, "Later", "nom", 1)
	joined := "package p\n\nfunc f() {\n\tpanic(`TODO: validate prénom`)\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 0 {
		t.Fatalf("kept diagnostic for a Unicode identifier prefix: %v", got)
	}
}

func TestTwoDotRangeDropsRawStringTextQuotedInComment(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tpanic(`\nother\n`)\n}\n"
	right := strings.Replace(base, "other", "x + y", 1)
	joined := "package p\n\nfunc f() {\n\tpanic(\"done\") // TODO: revisit `x + y,`\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 0 {
		t.Fatalf("kept diagnostic for raw-string text quoted in a comment: %v", got)
	}
}

func TestTwoDotRangeKeepsRetainedCommentAfterCompactedComma(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tprintln(\n\t\t1,\n\t)\n}\n"
	right := strings.Replace(base, "\t\t1,\n", "\t\t1, // TODO: finish\n", 1)
	joined := "package p\n\nfunc f() {\n\tprintln(1) // TODO: finish\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 1 {
		t.Fatalf("lost diagnostic with a retained trailing comment: %v", got)
	}
}

func TestTwoDotRangeKeepsAddedCommentWhenPreexistingCommentIsRemoved(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\t/* setup */\n\tprintln(1)\n}\n"
	right := strings.Replace(base, "\t/* setup */", "\t/* setup */ // TODO: validate input", 1)
	joined := "package p\n\nfunc f() {\n\tprintln(1) // TODO: validate input\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 1 {
		t.Fatalf("lost retained TODO after removal of a preexisting block comment: %v", got)
	}
}

func TestTwoDotRangeKeepsCodeWhenPreexistingCommentIsRemoved(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tprintln(\n\t\t\"ready\", // debug note\n\t)\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tprintln(\"TODO\")\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 1 {
		t.Fatalf("lost surviving code after removal of a preexisting comment: %v", got)
	}
}

func TestTwoDotRangeMapsRepeatedStatementsInOrder(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tprintln(\n\t\t1,\n\t)\n\tdefer panic(\"ready\")\n\tdefer panic(\"ready\")\n\tprintln(\n\t\t2,\n\t)\n}\n"
	right := strings.ReplaceAll(base, "ready", "TODO")
	joined := "package p\n\nfunc f() {\n\tprintln(1)\n\tdefer panic(\"TODO\") // first\n\tdefer panic(\"TODO\") // second\n\tprintln(2)\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 6); len(got) != 1 {
		t.Fatalf("lost second repeated statement diagnostic: %v", got)
	}
}

func TestTwoDotRangeKeepsCompactedRawStringOpeningBoundary(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tprintln(`\nTODO\n`)\n}\n"
	right := strings.Replace(base, "println(", "panic(", 1)
	joined := "package p\n\nfunc f() {\n\tpanic(`TODO`)\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 1 {
		t.Fatalf("lost compacted raw-string opening diagnostic: %v", got)
	}
}

func TestTwoDotRangeKeepsCRLFJoinedRawString(t *testing.T) {
	t.Chdir(t.TempDir())
	crlf := func(text string) string { return strings.ReplaceAll(text, "\n", "\r\n") }
	base := crlf("package p\n\nfunc f() {\n\tpanic(`\nLater\n`)\n}\n")
	right := crlf("package p\n\nfunc f() {\n\tpanic(`\nTODO\n`)\n}\n")
	joined := crlf("package p\n\nfunc f() {\n\tpanic(`TODO`)\n}\n")
	repo := committedRepo(t, map[string]string{
		".gitattributes": "*.go text eol=crlf\n",
		"p.go":           base,
	})
	path := filepath.Join(repo, "p.go")
	writeFile(t, path, right)
	git(t, repo, "commit", "-qam", "select raw string line")
	writeFile(t, path, joined)
	rev, err := finding.ResolveRevision(t.Context(), repo, "HEAD~1..HEAD")
	if err != nil {
		t.Fatal(err)
	}
	in := []finding.Finding{{Rule: "r", Pos: at(path, 4, 1)}}
	if got := process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev}); len(got) != 1 {
		t.Fatalf("lost CRLF joined raw-string diagnostic: %v", got)
	}
}

func TestTwoDotRangeDropsDeletedPureCommentBeforeMatchingCode(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tprintln(1)\n\t// TODO: old\n\tprintln(2)\n}\n"
	right := strings.Replace(base, "\t// TODO: old", "  // TODO: old", 1)
	joined := "package p\n\nfunc f() {\n\tpanic(\"TODO\")\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 0 {
		t.Fatalf("kept diagnostic after the comment was deleted: %v", got)
	}
}

func TestTwoDotRangeDropsStoredCRLFRawStringTextReusedAsCode(t *testing.T) {
	t.Chdir(t.TempDir())
	crlf := func(text string) string { return strings.ReplaceAll(text, "\n", "\r\n") }
	base := crlf("package p\n\nfunc f() {\n\tprintln(`\npanic(\"ready\")\n`)\n}\n")
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := crlf("package p\n\nfunc f() {\n\tpanic(\"TODO\")\n}\n")
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 0 {
		t.Fatalf("kept diagnostic for stored-CRLF raw-string text reused as code: %v", got)
	}
}

func TestTwoDotRangeAlignsDuplicateWithWholeReplacement(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tpanic(\"TODO\")\n\t}\n\tif b {\n\t\tpanic(\"ready\")\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif a { // first\n\t\tpanic(\"TODO\") // first panic\n\t} // end first\n\tif b { panic(\"TODO\") }\n}\n"
	repo := committedRepo(t, map[string]string{"p.go": base})
	path := filepath.Join(repo, "p.go")
	writeFile(t, path, right)
	git(t, repo, "commit", "-qam", "select second duplicate")
	writeFile(t, path, joined)
	rev, err := finding.ResolveRevision(t.Context(), repo, "HEAD~1..HEAD")
	if err != nil {
		t.Fatal(err)
	}
	in := []finding.Finding{
		{Rule: "r", Pos: at(path, 5, 1)},
		{Rule: "r", Pos: at(path, 7, 1)},
	}
	got := keys(process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev}))
	if want := []string{"p.go:7:1 r "}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestTwoDotRangeKeepsRawOpeningCommentMovedAfterCall(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tprintln(`\nbody\n`)\n}\n"
	right := strings.Replace(base, "\tprintln(`", "\tprintln(/* TODO: new */ `", 1)
	joined := "package p\n\nfunc f() {\n\tprintln(`body`) /* TODO: new */\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 1 {
		t.Fatalf("lost raw-opening comment moved after the compacted call: %v", got)
	}
}

func TestTwoDotRangeDoesNotCountDeletedDuplicateStatement(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tpanic(\"TODO\")\n\t}\n\tif b {\n\t\tpanic(\"ready\")\n\t}\n\tif c {\n\t\tpanic(\"TODO\") // legacy\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif b { panic(\"TODO\") }\n\tif c { panic(\"TODO\") } // legacy\n}\n"
	repo := committedRepo(t, map[string]string{"p.go": base})
	path := filepath.Join(repo, "p.go")
	writeFile(t, path, right)
	git(t, repo, "commit", "-qam", "select second duplicate")
	writeFile(t, path, joined)
	rev, err := finding.ResolveRevision(t.Context(), repo, "HEAD~1..HEAD")
	if err != nil {
		t.Fatal(err)
	}
	in := []finding.Finding{
		{Rule: "r", Pos: at(path, 4, 1)},
		{Rule: "r", Pos: at(path, 5, 1)},
	}
	got := keys(process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev}))
	if want := []string{"p.go:4:1 r "}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestTwoDotRangeDropsDeletedRawOpeningComment(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tprintln(`\nbody\n`) // FIXME: existing\n}\n"
	right := strings.Replace(base, "\tprintln(`", "\tprintln(/* TODO: new */ `", 1)
	joined := "package p\n\nfunc f() {\n\tprintln(`body`) // FIXME: existing\n}\n"
	if got := shortenedReplacementFindings(t, base, right, joined); len(got) != 0 {
		t.Fatalf("kept preexisting warning after the selected raw-opening comment was deleted: %v", got)
	}
}

func TestTwoDotRangeKeepsDuplicateWhenLaterBranchIsDeleted(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tpanic(\"ready\")\n\t}\n\tif b {\n\t\tpanic(\"TODO\")\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif a { panic(\"TODO\") }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 1 {
		t.Fatalf("lost surviving duplicate diagnostic after deleting the later branch: %v", got)
	}
}

func TestTwoDotRangeDropsDuplicateWhenEarlierBranchIsDeleted(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tpanic(\"ready\")\n\t}\n\tif b {\n\t\tpanic(\"TODO\")\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif b { panic(\"TODO\") }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 0 {
		t.Fatalf("kept deleted duplicate diagnostic after deleting the earlier branch: %v", got)
	}
}

func TestTwoDotRangeDoesNotUseSharedContextForDeletedDuplicate(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tprintln(\"start\")\n\t\tpanic(\"ready\")\n\t}\n\tif b {\n\t\tprintln(\"start\")\n\t\tpanic(\"TODO\")\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif b { println(\"start\"); panic(\"TODO\") }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 0 {
		t.Fatalf("used shared context to keep a deleted duplicate diagnostic: %v", got)
	}
}

func TestTwoDotRangeDistinguishesCompleteRawStringsInAlignment(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tpanic(`TODO`)\n\t}\n\tif b {\n\t\tpanic(`ready`)\n\t}\n\tif c {\n\t\tpanic(`ready`)\n\t}\n}\n"
	right := strings.Replace(base, "\t\tpanic(`ready`)\n\t}\n\tif c", "\t\tpanic(`TODO`)\n\t}\n\tif c", 1)
	joined := "package p\n\nfunc f() {\n\tif b && enabled { panic(`TODO`) }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 1 {
		t.Fatalf("lost diagnostic because distinct raw strings aligned identically: %v", got)
	}
}

func TestTwoDotRangeKeepsDuplicateCompactedRawOpenings(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tprintln(`\nTODO: first\n\t\t`)\n\t}\n\tif b {\n\t\tpanic(`\nTODO: second\n\t\t`)\n\t}\n}\n"
	right := strings.Replace(base, "println(", "panic(", 1)
	joined := "package p\n\nfunc f() {\n\tif a { panic(`TODO: first`) }\n\tif b { panic(`TODO: second`) }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 1 {
		t.Fatalf("lost compacted duplicate raw-opening diagnostic: %v", got)
	}
}

func TestTwoDotRangeExcludesChangesAfterRightEndpoint(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := committedRepo(t, map[string]string{"p.go": fiveLines})
	path := filepath.Join(repo, "p.go")
	rangeChanged := strings.Replace(fiveLines, "var two = 2", "var two = 22", 1)
	writeFile(t, path, rangeChanged)
	git(t, repo, "commit", "-qam", "range change")
	writeFile(t, path, strings.Replace(rangeChanged, "var three = 3", "var three = 33", 1))
	git(t, repo, "commit", "-qam", "after right endpoint")
	rev, err := finding.ResolveRevision(t.Context(), repo, "HEAD~2..HEAD~1")
	if err != nil {
		t.Fatal(err)
	}
	in := []finding.Finding{
		{Rule: "r", Pos: at(path, 4, 1)},
		{Rule: "r", Pos: at(path, 5, 1)},
	}
	got := keys(process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev}))
	if want := []string{"p.go:4:1 r "}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestTwoDotRangeFollowsPureRenameAfterRightEndpoint(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := committedRepo(t, map[string]string{"p.go": fiveLines})
	path := filepath.Join(repo, "p.go")
	writeFile(t, path, strings.Replace(fiveLines, "var two = 2", "var two = 22", 1))
	git(t, repo, "commit", "-qam", "range change")
	git(t, repo, "mv", "p.go", "q.go")
	git(t, repo, "commit", "-qm", "rename after right endpoint")
	rev, err := finding.ResolveRevision(t.Context(), repo, "HEAD~2..HEAD~1")
	if err != nil {
		t.Fatal(err)
	}
	renamed := filepath.Join(repo, "q.go")
	in := []finding.Finding{{Rule: "r", Pos: at(renamed, 4, 1)}}
	got := keys(process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev}))
	if want := []string{"q.go:4:1 r "}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestTwoDotRangeDoesNotWidenReplacementToNeighbors(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := committedRepo(t, map[string]string{"p.go": fiveLines})
	path := filepath.Join(repo, "p.go")
	rangeChanged := strings.Replace(fiveLines, "var two = 2", "var two = 22", 1)
	writeFile(t, path, rangeChanged)
	git(t, repo, "commit", "-qam", "range change")
	later := strings.Replace(rangeChanged, "var two = 22", "var two = 222", 1)
	later = strings.Replace(later, "var three = 3", "var three = 33", 1)
	writeFile(t, path, later)
	git(t, repo, "commit", "-qam", "replace selected and neighbor")
	rev, err := finding.ResolveRevision(t.Context(), repo, "HEAD~2..HEAD~1")
	if err != nil {
		t.Fatal(err)
	}
	in := []finding.Finding{
		{Rule: "r", Pos: at(path, 4, 1)},
		{Rule: "r", Pos: at(path, 5, 1)},
	}
	got := keys(process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev}))
	if want := []string{"p.go:4:1 r "}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestTwoDotEmptyRangeIgnoresDirtyCheckout(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := committedRepo(t, map[string]string{"p.go": fiveLines})
	path := filepath.Join(repo, "p.go")
	writeFile(t, path, strings.Replace(fiveLines, "var two = 2", "var two = 22", 1))
	rev, err := finding.ResolveRevision(t.Context(), repo, "HEAD..HEAD")
	if err != nil {
		t.Fatal(err)
	}
	in := []finding.Finding{{Rule: "r", Pos: at(path, 3, 1)}}
	if got := process(t, in, finding.Options{WorkDir: repo, NewFromRev: rev}); len(got) != 0 {
		t.Fatalf("empty range kept dirty-checkout findings: %v", got)
	}
}

func TestResolveRevisionAcceptsTreesAndSelectorsWithDots(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := committedRepo(t, map[string]string{"p.go": fiveLines})
	writeFile(t, filepath.Join(repo, "p.go"), strings.Replace(fiveLines, "var two = 2", "var two = 22", 1))
	git(t, repo, "commit", "-qam", "change")
	if _, err := finding.ResolveRevision(t.Context(), repo, "HEAD~1^{tree}..HEAD^{tree}"); err != nil {
		t.Fatalf("tree endpoints: %v", err)
	}
	if _, err := finding.ResolveRevision(t.Context(), repo, "HEAD^{/..}"); err != nil {
		t.Fatalf("selector with dots: %v", err)
	}
}

func TestTwoDotRangeUsesSurvivingBranchHeaderForDuplicateBodies(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tprintln(\"left\")\n\t\tprintln(\"right\")\n\t\tpanic(\"ready\")\n\t}\n\tif b {\n\t\tprintln(\"left\")\n\t\tprintln(\"right\")\n\t\tpanic(\"TODO\")\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif a { println(\"left\"); println(\"right\"); panic(\"TODO\") }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 1 {
		t.Fatalf("lost surviving duplicate diagnostic despite its branch header: %v", got)
	}
}

func TestTwoDotRangeDoesNotUseUnrelatedRawLiteralDelimiters(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tpanic(`\nTODO\n\t\t`)\n\t}\n\tif b {\n\t\tprintln(`Z`)\n\t\tprintln(`\nTODO\n\t\t`)\n\t}\n}\n"
	right := strings.Replace(base, "\t\tprintln(`\nTODO", "\t\tpanic(`\nTODO", 1)
	joined := "package p\n\nfunc f() {\n\tif b && enabled { panic(`TODO`) }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 1 {
		t.Fatalf("lost compacted panic diagnostic through unrelated raw-literal delimiters: %v", got)
	}
}

func TestTwoDotRangeDoesNotUseLaterNestedBranchHeader(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tprintln(\"left\")\n\t\tprintln(\"right\")\n\t\tpanic(\"ready\")\n\t}\n\tif b {\n\t\tprintln(\"left\")\n\t\tprintln(\"right\")\n\t\tpanic(\"TODO\")\n\t\tif a { println(\"cleanup\") }\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif b { println(\"left\"); println(\"right\"); panic(\"TODO\"); if a { println(\"cleanup\") } }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 0 {
		t.Fatalf("used a later nested branch header to keep a deleted duplicate diagnostic: %v", got)
	}
}

func TestTwoDotRangePrefersExactRawLiteralOverDeletedOpener(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tpanic(`TODO`)\n\t}\n\tif b {\n\t\tpanic(`ready`)\n\t}\n\tif c {\n\t\tpanic(`\nexisting\n\t\t`)\n\t}\n\tif d {\n\t\tprintln(`Z`)\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif b && enabled { panic(`TODO`) }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 1 {
		t.Fatalf("dropped the exact compact literal behind a deleted multiline opener: %v", got)
	}
}

func TestTwoDotRangeDoesNotUseClosedNestedBranchHeader(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tprintln(\"left\")\n\t\tprintln(\"right\")\n\t\tpanic(\"ready\")\n\t}\n\tif b {\n\t\tprintln(\"left\")\n\t\tprintln(\"right\")\n\t\tif a { println(\"cleanup\") }\n\t\tpanic(\"TODO\")\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif b { println(\"left\"); println(\"right\"); if a { println(\"cleanup\") }; panic(\"TODO\") }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 0 {
		t.Fatalf("used an already closed nested branch header to keep a deleted duplicate diagnostic: %v", got)
	}
}

func TestTwoDotRangeDoesNotUseClosedEmptyBranchHeader(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tprintln(\"left\")\n\t\tprintln(\"right\")\n\t\tpanic(\"ready\")\n\t}\n\tif b {\n\t\tprintln(\"left\")\n\t\tprintln(\"right\")\n\t\tpanic(\"TODO\")\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif a {}\n\tif b {\n\t\tprintln(\"left\")\n\t\tprintln(\"right\")\n\t\tpanic(\"TODO\")\n\t}\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 0 {
		t.Fatalf("used a closed empty branch header to keep a deleted duplicate diagnostic: %v", got)
	}
}

func TestTwoDotRangeKeepsCompactedCallWhenHeaderStaysSeparate(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tpanic(\"ready\")\n\t}\n\tif a {\n\t\tpanic(\"TODO\")\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif a { // first\n\t\tpanic(\"TODO\"); println(1)\n\t}\n\tif a { // second\n\t\tpanic(\"TODO\"); println(2) }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 5); len(got) != 1 {
		t.Fatalf("dropped a compacted diagnostic whose header stayed on a separate line: %v", got)
	}
}

func TestTwoDotRangeDoesNotReopenClosedBranchHeader(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tpanic(\"ready\")\n\t}\n\tif b {\n\t\tpanic(\"TODO\")\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif a {}\n\tif b && enabled {\n\t\tprintln(\"start\"); panic(\"TODO\") }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 6); len(got) != 0 {
		t.Fatalf("credited a closed header after a later branch reopened the brace count: %v", got)
	}
}

func TestTwoDotRangeKeepsCompactedCompositeLiteralBranch(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a == ([1]int{1}) {\n\t\tbad(\"ready\")\n\t}\n\tif b {\n\t\tbad(\"TODO\")\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif a == ([1]int{1}) { bad(\"TODO\") }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 1 {
		t.Fatalf("dropped a diagnostic behind a compacted composite literal branch: %v", got)
	}
}

func TestTwoDotRangeKeepsCompactedFunctionLiteralBranch(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif ok := func() bool { return true }(); ok {\n\t\tpanic(\"ready\")\n\t}\n\tif other {\n\t\tpanic(\"TODO\")\n\t}\n}\n"
	right := strings.Replace(base, "ready", "TODO", 1)
	joined := "package p\n\nfunc f() {\n\tif ok := func() bool { return true }(); ok { panic(\"TODO\") }\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 4); len(got) != 1 {
		t.Fatalf("dropped a diagnostic behind a compacted function literal branch: %v", got)
	}
}

func TestTwoDotRangeDropsDeletedDuplicateNestedInSurvivingBranch(t *testing.T) {
	t.Chdir(t.TempDir())
	base := "package p\n\nfunc f() {\n\tif a {\n\t\tbad(\"same\")\n\t}\n\tif a {\n\t\tbad(\"ready\")\n\t}\n}\n"
	right := strings.Replace(base, "ready", "same", 1)
	joined := "package p\n\nfunc f() {\n\tif a { // keep\n\t\tif b { bad(\"same\") }\n\t} // keep\n}\n"
	if got := shortenedReplacementFindingsAtLine(t, base, right, joined, 5); len(got) != 0 {
		t.Fatalf("kept a deleted diagnostic through a nested surviving duplicate: %v", got)
	}
}

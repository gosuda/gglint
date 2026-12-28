package misspell_test

import (
	"strings"
	"testing"
)

func TestCleanSpellingAllocationBudget(t *testing.T) {
	const clean = "package p\n\n" +
		"// Add returns the sum values callers receive.\n" +
		"func Add(a, b int) int { return a + b }\n"
	if allocs := testing.AllocsPerRun(20, func() { _ = fixComments(t, clean) }); allocs > 5000 {
		t.Fatalf("clean spelling pass: %v allocations, want at most 5000", allocs)
	} else {
		t.Logf("clean spelling pass: %v allocations", allocs)
	}
	t.Parallel()
	if got := fixComments(t, clean); got != clean {
		t.Fatalf("clean source changed: got %q, want %q", got, clean)
	}
	typo := "rec" + "ieve"
	dirty := strings.Replace(clean, "receive", typo, 1)
	if got := fixComments(t, dirty); got != clean {
		t.Fatalf("corrected source: got %q, want %q", got, clean)
	}
}

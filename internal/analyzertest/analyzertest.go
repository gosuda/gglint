package analyzertest

import (
	"fmt"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/analysistest"
	"golang.org/x/tools/go/packages"
)

type factTolerant struct{ t testing.TB }

func (f factTolerant) Errorf(format string, args ...any) {
	f.t.Helper()
	message := fmt.Sprintf(format, args...)
	if strings.Contains(message, ": unexpected fact: ") {
		return
	}
	f.t.Error(message)
}

func RunIgnoringFacts(tb testing.TB, dir string, a *analysis.Analyzer, patterns ...string) []*analysistest.Result {
	tb.Helper()
	return analysistest.Run(factTolerant{tb}, dir, a, patterns...)
}

// RootOnlyPackages copies roots without their dependency edges. checker.Analyze
// recursively analyzes Imports for fact-producing analyzers such as ctrlflow.
// Use this only for fixtures whose expected behavior cannot depend on imported
// facts, including ctrlflow's noReturn facts. The roots retain their own syntax
// and type information, including the types of imported objects.
func RootOnlyPackages(roots []*packages.Package) []*packages.Package {
	pkgs := make([]*packages.Package, len(roots))
	for i, pkg := range roots {
		root := *pkg
		root.Imports = nil
		pkgs[i] = &root
	}
	return pkgs
}

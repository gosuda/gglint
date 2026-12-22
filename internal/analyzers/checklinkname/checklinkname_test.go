package checklinkname

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/gosuda/gglint/internal/analyzertest"
)

func TestCheckLinkname(t *testing.T) {
	t.Parallel()
	analyzertest.RunIgnoringFacts(t, analysistest.TestData(), Analyzer, "linkname/remote", "linkname/local", "linkname/cmd", "linkname/samepackagepush", "linkname/crosspackagepush", "linkname/renamedlib", "linkname/renamedpull", "linkname/chainedlib", "linkname/chainedpull", "example.org/selfmain.v2")
}

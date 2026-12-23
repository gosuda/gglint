package vettool

import (
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"golang.org/x/tools/go/analysis"

	"github.com/gosuda/gglint/internal/config"
	"github.com/gosuda/gglint/internal/rules"
)

func TestReportingSharesDirectiveReadAndFailure(t *testing.T) {
	t.Parallel()
	const name = "/work/a.go"
	const src = "package p\r\nvar X = 1 //nolint:probe // intentional\r\n"
	for _, tc := range []struct {
		name string
		data string
		err  error
	}{
		{"read failure", "", fs.ErrPermission},
		{"truncated", "package p\r\n", nil},
		{"same size edit", strings.Replace(src, "probe", "other", 1), nil},
		{"unchanged", src, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, _ := refusedEngine(t, true)
			e.known["probe"], e.selected["probe"] = true, true
			var reads, reports atomic.Int32
			pass := newPass(t, name, src, func(analysis.Diagnostic) { reports.Add(1) })
			pass.ReadFile = func(string) ([]byte, error) {
				reads.Add(1)
				return []byte(tc.data), tc.err
			}
			probe := probeRule()
			probe.Build = func(config.Config) []*analysis.Analyzer {
				return []*analysis.Analyzer{{Name: "probe", Run: func(p *analysis.Pass) (any, error) {
					p.Report(editAt(p.Files[0].Decls[0].Pos()))
					return nil, nil
				}}}
			}
			analyzers := e.analyzers([]rules.Rule{probe, probe}, false)
			errs := make([]error, len(analyzers))
			var wg sync.WaitGroup
			for i, a := range analyzers {
				wg.Go(func() { _, errs[i] = a.Run(pass) })
			}
			wg.Wait()
			_, err := e.nolintAnalyzer(nil).Run(pass)
			if reads.Load() != 1 || reports.Load() != 0 {
				t.Fatalf("reads = %d, reports = %d, want 1 read and no reports", reads.Load(), reports.Load())
			}
			if !errors.Is(errs[0], err) || !errors.Is(errs[1], err) {
				t.Fatalf("different scan results: %v, %v, %v", errs[0], errs[1], err)
			}
			if tc.data == src {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), name) || tc.err != nil && !errors.Is(err, tc.err) {
				t.Fatalf("error = %v, want filename and cause %v", err, tc.err)
			}
		})
	}
}

func TestReportingRejectsNewDirectivesWithUnchangedFileSize(t *testing.T) {
	t.Parallel()
	const prefix = "package p\nvar X = 1 "
	const directive = "//nolint:printf"
	for _, tc := range []struct {
		name    string
		parsed  string
		current string
		changed bool
	}{
		{"ordinary comment", "//xxxxxx:printf", directive, true},
		{"no previous comments", strings.Repeat(" ", len(directive)), directive, true},
		{"block comment", "/* //nolint:printf */", "/* //nolint:printf */", false},
		{"string literal", "+ len(\"//nolint:printf\")", "+ len(\"//nolint:printf\")", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, _ := refusedEngine(t, true)
			var reports int
			pass := newPass(t, "/work/a.go", prefix+tc.parsed+"\n", func(analysis.Diagnostic) { reports++ })
			pass.ReadFile = func(string) ([]byte, error) {
				return []byte(prefix + tc.current + "\n"), nil
			}
			probe := e.analyzers([]rules.Rule{probeRule()}, false)[0]
			_, err := probe.Run(pass)
			if tc.changed {
				if err == nil || !strings.Contains(err.Error(), "/work/a.go") || reports != 0 {
					t.Fatalf("changed directive: err = %v, reports = %d, want source error and no report", err, reports)
				}
			} else if err != nil || reports != 1 {
				t.Fatalf("unchanged source: err = %v, reports = %d, want one report", err, reports)
			}
		})
	}
}

func TestFactsOnlySkipsDirectiveReads(t *testing.T) {
	t.Parallel()
	e := newTestEngine(t, config.Config{Mode: config.Standard})
	pass := newPass(t, "/work/a.go", "package p\nvar X = 1 //nolint:probe // reason\n", func(analysis.Diagnostic) {})
	pass.ReadFile = func(string) ([]byte, error) {
		t.Fatal("facts-only unit requested directive source")
		return nil, fs.ErrPermission
	}
	probe := probeRule()
	a := probe.Build(e.cfg)[0]
	a.FactTypes = []analysis.Fact{new(boomFact)}
	producers := e.factsOnly([]rules.Rule{probe})
	if len(producers) != 1 {
		t.Fatalf("got %d fact producers, want 1", len(producers))
	}
	if _, err := producers[0].Run(pass); err != nil {
		t.Fatal(err)
	}
}

var packageSources = map[string]string{
	"/work/p/a.go": "package p\n\nvar A = 1\n",
	"/work/p/b.go": "package p\n\n//nolint:reader // b is suppressed\nvar B = 2\n",
	"/work/p/c.go": "package p\n\nvar C = 3\n",
}

func readSource(name string) ([]byte, error) {
	src, ok := packageSources[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(src), nil
}

func multiFilePass(t *testing.T) *analysis.Pass {
	t.Helper()
	pass := &analysis.Pass{Fset: token.NewFileSet(), ReadFile: readSource}
	for _, name := range []string{"/work/p/a.go", "/work/p/b.go", "/work/p/c.go"} {
		f, err := parser.ParseFile(pass.Fset, name, packageSources[name], parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		pass.Files = append(pass.Files, f)
	}
	return pass
}

func readerRule(name string, wrongReads chan<- string) rules.Rule {
	reader := &analysis.Analyzer{
		Name: name,
		Doc:  "reads every file and reports the first declaration of each",
		Run: func(pass *analysis.Pass) (any, error) {
			for _, f := range pass.Files {
				filename := pass.Fset.File(f.FileStart).Name()
				if got, err := pass.ReadFile(filename); err != nil || string(got) != packageSources[filename] {
					wrongReads <- filename
				}
				pass.Reportf(f.Decls[0].Pos(), "declaration")
			}
			if _, err := pass.ReadFile("/work/p/missing.go"); !errors.Is(err, fs.ErrNotExist) {
				wrongReads <- "/work/p/missing.go"
			}
			return nil, nil
		},
	}
	return rules.Rule{Name: name, Build: func(config.Config) []*analysis.Analyzer { return []*analysis.Analyzer{reader} }}
}

func TestConcurrentAnalyzersReadEachFileOwnBytesAndDirectives(t *testing.T) {
	t.Parallel()
	e := newTestEngine(t, config.Config{Mode: config.Standard, Tests: true})
	e.known["reader"], e.selected["reader"] = true, true
	pass := multiFilePass(t)
	var mu sync.Mutex
	kept := map[string]int{}
	pass.Report = func(d analysis.Diagnostic) {
		mu.Lock()
		defer mu.Unlock()
		kept[pass.Fset.File(d.Pos).Name()]++
	}
	wrongReads := make(chan string, 2*(len(packageSources)+1))
	analyzers := e.analyzers([]rules.Rule{readerRule("reader", wrongReads), readerRule("other", wrongReads)}, false)
	var wg sync.WaitGroup
	for _, a := range analyzers {
		wg.Go(func() {
			if _, err := a.Run(pass); err != nil {
				t.Errorf("run %s: %v", a.Name, err)
			}
		})
	}
	wg.Wait()
	close(wrongReads)
	for name := range wrongReads {
		t.Errorf("ReadFile(%q) did not return that file's own result", name)
	}
	want := map[string]int{"/work/p/a.go": 2, "/work/p/b.go": 1, "/work/p/c.go": 2}
	for file, n := range want {
		if kept[file] != n {
			t.Errorf("%s: kept %d findings, want %d", file, kept[file], n)
		}
	}
}

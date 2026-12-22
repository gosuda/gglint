package checklinkname

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"golang.org/x/tools/go/analysis"
)

func TestSplitImportPathKeepsDottedImportPath(t *testing.T) {
	t.Parallel()
	pkg := types.NewPackage("runtime", "runtime")
	cases := []struct{ symbol, path, name string }{
		{"golang.org/x/net/internal/http3_test.protocolSetHTTP3", "golang.org/x/net/internal/http3_test", "protocolSetHTTP3"},
		{"sync.runtime_canSpin", "sync", "runtime_canSpin"},
		{"runtime..inittask", "runtime", ".inittask"},
		{"fastrand", "runtime", "fastrand"},
	}
	for _, tc := range cases {
		path, name := splitImportPath(pkg, tc.symbol)
		if path != tc.path || name != tc.name {
			t.Errorf("splitImportPath(%q) = %q, %q; want %q, %q", tc.symbol, path, name, tc.path, tc.name)
		}
	}
}

func TestSplitImportPathWithOverlappingImports(t *testing.T) {
	t.Parallel()
	lib := types.NewPackage("example.org/lib", "lib")
	longer := types.NewPackage("example.org/lib.v2", "libv2")
	bridge := types.NewPackage("example.org/bridge", "bridge")
	bridge.SetImports([]*types.Package{longer})
	pkg := types.NewPackage("example.org/app.v2", "app")
	pkg.SetImports([]*types.Package{lib, bridge})
	cases := []struct{ symbol, path, name string }{
		{"example.org/app.v2.scale", "example.org/app.v2", "scale"},
		{"example.org/lib.v2.DoThing", "example.org/lib.v2", "DoThing"},
		{"example.org/lib.DoThing", "example.org/lib", "DoThing"},
		{"example.org/lib.v2.Server.ServeHTTP", "example.org/lib.v2", "Server.ServeHTTP"},
		{"example.org/library.DoThing", "example.org/library", "DoThing"},
		{"example.org/lib.v2x.DoThing", "example.org/lib", "v2x.DoThing"},
		{"example.org/lib%2ev2.DoThing", "example.org/lib.v2", "DoThing"},
	}
	for _, tc := range cases {
		path, name := splitImportPath(pkg, tc.symbol)
		if path != tc.path || name != tc.name {
			t.Errorf("splitImportPath(%q) = %q, %q; want %q, %q", tc.symbol, path, name, tc.path, tc.name)
		}
	}
}

func TestRecordPushesRecordsOnlyDefinitions(t *testing.T) {
	t.Parallel()
	const src = `package p

//go:linkname push other.defined
func push(n int) bool { return n > 0 }

//go:linkname pull other.pulled
func pull(n int) bool
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := new(types.Config).Check("p", fset, []*ast.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rs := findAllSymbols(pkg)
	want := rs["p"]["push"]
	recordPushes(&analysis.Pass{Pkg: pkg}, []*ast.File{f}, rs)
	if got, ok := rs["other"]["defined"]; !ok || got != want {
		t.Errorf("rs[other][defined] = %q, %t; want push's signature %q", got, ok, want)
	}
	if sig, ok := rs["p"]["push"]; ok {
		t.Errorf("rs[p][push] = %q; want absent after the push renames it", sig)
	}
	if sig, ok := rs["other"]["pulled"]; ok {
		t.Errorf("rs[other][pulled] = %q; want absent, a body-less local pulls the symbol", sig)
	}
}

func TestRecordPushesRecordsDottedSelfDefinitions(t *testing.T) {
	t.Parallel()
	const src = `package main

//go:linkname scale example.org/selfmain.v2.scale
func scale(x int) int { return x * 2 }

//go:linkname halve example.org/selfmain%2ev2.halve
func halve(x int) int { return x / 2 }
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "main.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := new(types.Config).Check("example.org/selfmain.v2", fset, []*ast.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rs := findAllSymbols(pkg)
	recordPushes(&analysis.Pass{Pkg: pkg}, []*ast.File{f}, rs)
	for _, name := range []string{"scale", "halve"} {
		if got, ok := rs["example.org/selfmain.v2"][name]; !ok || got == "" {
			t.Errorf("rs[example.org/selfmain.v2][%s] = %q, %t; want a recorded push signature", name, got, ok)
		}
	}
}

func TestRecordPushesKeepsChainedDefinitions(t *testing.T) {
	t.Parallel()
	const src = `package p

//go:linkname first p.second
func first(n int) int { return n }

//go:linkname second p.third
func second(s string) string { return s }
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := new(types.Config).Check("p", fset, []*ast.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rs := findAllSymbols(pkg)
	firstSignature := rs["p"]["first"]
	secondSignature := rs["p"]["second"]
	recordPushes(&analysis.Pass{Pkg: pkg}, []*ast.File{f}, rs)
	if got := rs["p"]["second"]; got != firstSignature {
		t.Errorf("rs[p][second] = %q, want the first push signature %q", got, firstSignature)
	}
	if got := rs["p"]["third"]; got != secondSignature {
		t.Errorf("rs[p][third] = %q, want the second push signature %q", got, secondSignature)
	}
	if got, ok := rs["p"]["first"]; ok {
		t.Errorf("rs[p][first] = %q; want absent after the push renames it", got)
	}
}

func TestRecordPushesResolvesExportedPullTarget(t *testing.T) {
	t.Parallel()
	const src = `package p

//go:linkname pull p.Export
func pull(n int) int

func Export(n int) int { return n }
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := new(types.Config).Check("p", fset, []*ast.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rs := findAllSymbols(pkg)
	recordPushes(&analysis.Pass{Pkg: pkg}, []*ast.File{f}, rs)
	if got, ok := rs["p"]["Export"]; !ok || got == "" {
		t.Errorf("rs[p][Export] = %q, %t; want the exported pull target signature", got, ok)
	}
}

func TestRecordPushesResolvesSelfLinkedExportedPullTarget(t *testing.T) {
	t.Parallel()
	const src = `package p

//go:linkname pull p.Export
func pull(n int) int

//go:linkname Export p.Export
func Export(n int) int { return n }
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := new(types.Config).Check("p", fset, []*ast.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rs := findAllSymbols(pkg)
	recordPushes(&analysis.Pass{Pkg: pkg}, []*ast.File{f}, rs)
	if got, ok := rs["p"]["Export"]; !ok || got == "" {
		t.Errorf("rs[p][Export] = %q, %t; want the self-linked exported target signature", got, ok)
	}
}

func TestRecordPushesRejectsBareSelfLinkedExportedPullTarget(t *testing.T) {
	t.Parallel()
	const src = `package p

//go:linkname pull p.Export
func pull(n int) int

//go:linkname Export ` + "Export" + `
func Export(n int) int { return n }
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := new(types.Config).Check("p", fset, []*ast.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rs := findAllSymbols(pkg)
	recordPushes(&analysis.Pass{Pkg: pkg}, []*ast.File{f}, rs)
	if got, ok := rs["p"]["Export"]; ok {
		t.Errorf("rs[p][Export] = %q, %t; want absent because the bare alias redirects the object-file symbol", got, ok)
	}
}

func TestRecordPushesRejectsBodilessExportedPullTarget(t *testing.T) {
	t.Parallel()
	const src = `package p

//go:linkname Export q.target
func Export(n int) int

//go:linkname pull p.Export
func pull(n int) int
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := new(types.Config).Check("p", fset, []*ast.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rs := findAllSymbols(pkg)
	recordPushes(&analysis.Pass{Pkg: pkg}, []*ast.File{f}, rs)
	if got, ok := rs["p"]["Export"]; ok {
		t.Errorf("rs[p][Export] = %q; want absent, the exported declaration pulls q.target", got)
	}
}

func TestRecordPushesResolvesAssemblyExportedPullTarget(t *testing.T) {
	t.Parallel()
	const src = `package p

//go:linkname pull p.Export
func pull(n int) int

func Export(n int) int
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := new(types.Config).Check("p", fset, []*ast.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rs := findAllSymbols(pkg)
	recordPushes(&analysis.Pass{Pkg: pkg}, []*ast.File{f}, rs)
	if got, ok := rs["p"]["Export"]; !ok || got == "" {
		t.Errorf("rs[p][Export] = %q, %t; want the assembly-implemented target signature", got, ok)
	}
}

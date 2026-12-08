package checklinkname

import (
	"go/ast"
	"go/build"
	"go/types"
	"path/filepath"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// linknameFiles returns the files outside GOROOT, whose linknames are checked.
// GOROOT pulls may resolve to assembly the analyzer cannot see, so the linker
// owns them and nothing in GOROOT is reported. GOROOT pushes still define
// symbols that checked pulls resolve against, so recordPushes adds them to rs.
func linknameFiles(pass *analysis.Pass, rs ResolvedSymbols) []*ast.File {
	root := realPath(filepath.Join(build.Default.GOROOT, "src")) + string(filepath.Separator)
	var checked, toolchain []*ast.File
	for _, f := range pass.Files {
		if strings.HasPrefix(realPath(pass.Fset.File(f.Package).Name()), root) {
			toolchain = append(toolchain, f)
		} else {
			checked = append(checked, f)
		}
	}
	recordPushes(pass, toolchain, rs)
	return checked
}

// recordPushes adds to rs only push definitions from files, the GOROOT files
// of the package, each under its remote package. A linkname on a function with
// a body pushes it as the remote symbol, in this package or another, and a
// linkname on a body-less function pulls the remote symbol and adds nothing.
func recordPushes(pass *analysis.Pass, files []*ast.File, rs ResolvedSymbols) {
	bodies := functionsWithBody(files)
	silent := *pass
	silent.Report = func(analysis.Diagnostic) {}
	localSymbols := rs[pass.Pkg.Path()]
	for _, f := range files {
		for _, sym := range findLinknames(&silent, f) {
			sig, ok := localSymbols[sym.local]
			if !ok || !bodies[sym.local] {
				continue
			}
			remotePackage, remoteName := splitImportPath(pass.Pkg, sym.remote)
			if rs[remotePackage] == nil {
				rs[remotePackage] = make(map[string]string)
			}
			rs[remotePackage][remoteName] = sig
		}
	}
}

func functionsWithBody(files []*ast.File) map[string]bool {
	names := make(map[string]bool)
	for _, f := range files {
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Body != nil {
				names[fn.Name.Name] = true
			}
		}
	}
	return names
}

// splitImportPath splits a linkname target at the first dot after the last
// slash, so a dotted import path such as golang.org/x/net/... stays whole.
// splitSymbol splits at the first dot, and a key it cut would enter rs as a
// package named "golang".
func splitImportPath(pkg *types.Package, symbol string) (packagePath, name string) {
	slash := strings.LastIndex(symbol, "/") + 1
	dot := strings.Index(symbol[slash:], ".")
	if dot < 0 {
		return pkg.Path(), symbol
	}
	return symbol[:slash+dot], symbol[slash+dot+1:]
}

func realPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

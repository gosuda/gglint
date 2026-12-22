package checklinkname

import (
	"go/ast"
	"go/build"
	"go/types"
	"maps"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"
)

// linknameFiles returns the files outside GOROOT, whose linknames are checked.
// GOROOT pulls may resolve to assembly the analyzer cannot see, so the linker
// owns them and nothing in GOROOT is reported. Pushes still define symbols
// that checked pulls resolve against, so recordPushes adds them to rs.
func linknameFiles(pass *analysis.Pass, rs ResolvedSymbols) []*ast.File {
	root := realPath(filepath.Join(build.Default.GOROOT, "src")) + string(filepath.Separator)
	var checked []*ast.File
	for _, f := range pass.Files {
		if !strings.HasPrefix(realPath(pass.Fset.File(f.Package).Name()), root) {
			checked = append(checked, f)
		}
	}
	recordPushes(pass, pass.Files, rs)
	return checked
}

// recordPushes builds the exported definition map from an unmodified snapshot
// of declaration signatures. A linkname on a function with a body pushes it as
// the remote symbol, in this package or another; the source name no longer
// denotes a defined object-file symbol. A body-less function pulls the remote
// symbol and adds nothing.
type linknamePush struct {
	local, remotePackage, remoteName, signature string
}

func recordPushes(pass *analysis.Pass, files []*ast.File, rs ResolvedSymbols) {
	pkgPath := pass.Pkg.Path()
	original := rs[pkgPath]
	if original == nil {
		return
	}
	exported := maps.Clone(original)
	rs[pkgPath] = exported
	pushes := collectPushes(pass, files, original, exported)
	for _, p := range pushes {
		delete(exported, p.local)
	}
	for _, p := range pushes {
		target := exported
		if p.remotePackage != pkgPath {
			if rs[p.remotePackage] == nil {
				rs[p.remotePackage] = make(map[string]string)
			}
			target = rs[p.remotePackage]
		}
		target[p.remoteName] = p.signature
	}
}

func collectPushes(pass *analysis.Pass, files []*ast.File, original, exported map[string]string) []linknamePush {
	bodies := functionsWithBody(files)
	silent := *pass
	silent.Report = func(analysis.Diagnostic) {}
	var symbols []linknameSymbols
	redirected := make(map[string]bool)
	for _, f := range files {
		for _, sym := range findLinknames(&silent, f) {
			symbols = append(symbols, sym)
			remotePackage, remoteName := splitImportPath(pass.Pkg, sym.remote)
			if sym.remote == sym.local || remotePackage != pass.Pkg.Path() || remoteName != sym.local {
				redirected[sym.local] = true
			}
		}
	}
	var pushes []linknamePush
	for _, sym := range symbols {
		if !bodies[sym.local] {
			recordExportedPullTarget(pass, exported, sym, redirected)
			continue
		}
		sig, ok := original[sym.local]
		if !ok {
			continue
		}
		remotePackage, remoteName := splitImportPath(pass.Pkg, sym.remote)
		pushes = append(pushes, linknamePush{sym.local, remotePackage, remoteName, sig})
	}
	return pushes
}

// recordExportedPullTarget records a same-package exported function that a
// body-less linkname pulls. findAllSymbols omits exported functions to keep
// facts small; this adds only the targets resolution needs. A bodiless target
// can still be defined by assembly, so only another linkname redirect rules
// out its object-file name here.
func recordExportedPullTarget(pass *analysis.Pass, exported map[string]string, sym linknameSymbols, redirected map[string]bool) {
	remotePackage, remoteName := splitImportPath(pass.Pkg, sym.remote)
	if remotePackage != pass.Pkg.Path() || redirected[remoteName] {
		return
	}
	obj, ok := pass.Pkg.Scope().Lookup(remoteName).(*types.Func)
	if !ok || !obj.Exported() {
		return
	}
	sig, _ := simplifyType(obj.Type(), 4)
	exported[remoteName] = sig
}

// declaredLinknameSymbol reads the type-checked declaration rather than the
// mutable object-file symbol map. A push can install its destination over the
// name of a later declaration, so indexing that map again would compare the
// later directive against the earlier push instead of its own declaration.
func declaredLinknameSymbol(pass *analysis.Pass, sym linknameSymbols, fallback map[string]string) (string, bool) {
	obj, ok := pass.Pkg.Scope().Lookup(sym.local).(*types.Func)
	if !ok || obj.Exported() {
		sig, ok := fallback[sym.local]
		return sig, ok
	}
	sig, _ := simplifyType(obj.Type(), 4)
	return sig, true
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

// splitImportPath splits a linkname target into package path and name. Only
// a final element with more than one dot is ambiguous, so only then does it
// search reachable packages.
func splitImportPath(pkg *types.Package, symbol string) (packagePath, name string) {
	slash := strings.LastIndex(symbol, "/") + 1
	if strings.Count(symbol[slash:], ".") > 1 {
		if reachablePath, reachableName, ok := splitAtReachablePackage(pkg, symbol); ok {
			return reachablePath, reachableName
		}
	}
	if slash == 0 {
		packagePath, name = splitSymbol(pkg, symbol)
		return unescapePackagePrefix(packagePath), name
	}
	dot := strings.Index(symbol[slash:], ".")
	if dot < 0 {
		return pkg.Path(), symbol
	}
	return unescapePackagePrefix(symbol[:slash+dot]), symbol[slash+dot+1:]
}

func unescapePackagePrefix(path string) string {
	if !strings.Contains(path, "%") {
		return path
	}
	out := make([]byte, 0, len(path))
	for i := 0; i < len(path); {
		if path[i] != '%' {
			out = append(out, path[i])
			i++
			continue
		}
		if i+2 >= len(path) {
			return path
		}
		b, err := strconv.ParseUint(path[i+1:i+3], 16, 8)
		if err != nil {
			return path
		}
		out = append(out, byte(b))
		i += 3
	}
	return string(out)
}

// splitAtReachablePackage returns the longest reachable package path that
// prefixes symbol at a dot, with the remaining suffix as the name.
func splitAtReachablePackage(pkg *types.Package, symbol string) (packagePath, name string, ok bool) {
	lastSlash := strings.LastIndex(symbol, "/")
	for _, dep := range typeutil.Dependencies(pkg) {
		path := dep.Path()
		if len(path) <= len(packagePath) || len(path) <= lastSlash {
			continue
		}
		rest, found := strings.CutPrefix(symbol, path)
		suffix, dotted := strings.CutPrefix(rest, ".")
		if found && dotted {
			packagePath = path
			name = suffix
		}
	}
	return packagePath, name, packagePath != ""
}

func realPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

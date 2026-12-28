package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"hash"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/gosuda/gglint/internal/driver"
)

var errUnverified = errors.New("cannot verify lint inputs")

type inputDigest struct {
	h   hash.Hash
	buf []byte
}

func (d *inputDigest) field(value string) {
	d.buf = strconv.AppendInt(d.buf[:0], int64(len(value)), 10)
	d.buf = append(d.buf, ':')
	d.buf = append(d.buf, value...)
	_, _ = d.h.Write(d.buf)
}

func appendFileID[T uint32 | uint64](dst []byte, id T) []byte {
	return strconv.AppendUint(dst, uint64(id), 10)
}

func (d *inputDigest) stamp(name string, info fs.FileInfo) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || (!info.IsDir() && !info.Mode().IsRegular()) {
		return errUnverified
	}
	d.field(name)
	d.buf = appendFileID(d.buf[:0], st.Dev)
	d.buf = appendFileID(append(d.buf, ':'), st.Ino)
	for _, n := range [...]int64{st.Ctim.Nano(), info.ModTime().UnixNano(), info.Size(), int64(info.Mode())} {
		d.buf = strconv.AppendInt(append(d.buf, ':'), n, 10)
	}
	_, _ = d.h.Write(append(d.buf, ';'))
	return nil
}

func (d *inputDigest) file(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return errUnverified
	}
	return d.stamp(name, info)
}

func (d *inputDigest) installed(ctx context.Context, root string) error {
	return filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if cancelErr := ctx.Err(); cancelErr != nil {
			return cancelErr
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		return d.stamp(name, info)
	})
}

func (d *inputDigest) module(ctx context.Context, root string) error {
	files, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer files.Close()
	return d.walkModule(ctx, files)
}

func ignoredPackageDir(name string) bool {
	return name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

func (d *inputDigest) walkModule(ctx context.Context, root *os.Root) error {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if cancelErr := ctx.Err(); cancelErr != nil {
			return cancelErr
		}
		if entry.IsDir() && ignoredPackageDir(entry.Name()) {
			continue
		}
		if sourceErr := d.source(ctx, root, entry); sourceErr != nil {
			return sourceErr
		}
	}
	d.field("")
	return nil
}

func (d *inputDigest) source(ctx context.Context, root *os.Root, entry fs.DirEntry) error {
	name := entry.Name()
	info, err := entry.Info()
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() && !sourceInput(name) {
		return nil
	}
	if stampErr := d.stamp(name, info); stampErr != nil {
		return stampErr
	}
	if info.IsDir() {
		child, openErr := root.OpenRoot(name)
		if openErr != nil {
			return openErr
		}
		defer child.Close()
		return d.walkModule(ctx, child)
	}
	return d.content(ctx, root, name, info)
}

func (d *inputDigest) content(ctx context.Context, root *os.Root, name string, info fs.FileInfo) error {
	file, openErr := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if openErr != nil {
		return openErr
	}
	defer file.Close()
	opened, statErr := file.Stat()
	if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return errUnverified
	}
	n, copyErr := io.Copy(d.h, file)
	if copyErr != nil || n != info.Size() {
		return errUnverified
	}
	return ctx.Err()
}

func sourceInput(name string) bool {
	if name == "go.mod" || name == "go.sum" || name == "default.pgo" {
		return true
	}
	switch filepath.Ext(name) {
	case ".go", ".s", ".S", ".syso", ".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".hxx", ".m", ".f", ".F", ".for", ".f90", ".swig", ".swigcxx", ".sx":
		return true
	}
	return false
}

func (d *inputDigest) toolchain(ctx context.Context, inv driver.Invocation) error {
	goPath, err := exec.LookPath("go")
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "go", "env", "-json", "GOFLAGS", "GOENV", "GO111MODULE", "GOMOD", "GOWORK",
		"GOROOT", "GOTOOLDIR", "GOOS", "GOARCH", "GOHOSTOS", "GOHOSTARCH", "GOAMD64", "GOARM", "GOARM64", "GO386", "GOMIPS", "GOMIPS64",
		"GOPPC64", "GORISCV64", "GOWASM", "GOVERSION", "GOEXPERIMENT", "GOTOOLCHAIN", "GOFIPS140", "GODEBUG",
		"CGO_ENABLED", "GOCACHE", "GOCACHEPROG", "GOMODCACHE", "GOPATH", "GOTMPDIR")
	cmd.Dir = inv.WorkDir
	out, err := cmd.Output()
	if err != nil {
		return err
	}
	var env map[string]string
	if err := json.Unmarshal(out, &env); err != nil || !supportedGo(env, inv.WorkDir) {
		return errUnverified
	}
	d.field(string(out))
	return d.installation(ctx, inv, goPath, env)
}

func (d *inputDigest) objdump(tools string) error {
	objdump := filepath.Join(tools, "objdump")
	info, err := os.Stat(objdump)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		d.field("cmd/objdump from GOROOT/src")
		return nil
	case err != nil || !info.Mode().IsRegular():
		return errUnverified
	default:
		return d.stamp(objdump, info)
	}
}

func (d *inputDigest) installation(ctx context.Context, inv driver.Invocation, goPath string, env map[string]string) error {
	if err := d.buildDirs(env); err != nil {
		return err
	}
	tools := env["GOTOOLDIR"]
	for _, file := range []string{
		inv.Exe, inv.ConfigFile, goPath, filepath.Join(env["GOROOT"], "bin", "go"),
		filepath.Join(tools, "compile"), filepath.Join(tools, "asm"),
	} {
		if err := d.file(ctx, file); err != nil {
			return err
		}
	}
	if err := d.objdump(tools); err != nil {
		return err
	}
	for _, dir := range []string{"src", "pkg/include"} {
		if err := d.installed(ctx, filepath.Join(env["GOROOT"], dir)); err != nil {
			return err
		}
	}
	return nil
}

func (d *inputDigest) buildDirs(env map[string]string) error {
	tmp := env["GOTMPDIR"]
	if tmp == "" {
		tmp = os.TempDir()
	}
	if err := writableDir(tmp); err != nil {
		return err
	}
	d.field(tmp)
	err := writableDir(env["GOCACHE"])
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

const writeAndSearch = 3

func writableDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return errUnverified
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errUnverified
	}
	if err := syscall.Access(dir, writeAndSearch); err != nil {
		return errUnverified
	}
	return nil
}

func supportedGo(env map[string]string, wd string) bool {
	switch env["GOFLAGS"] {
	case "", "-mod=readonly", "-mod=mod":
		return env["GOMOD"] == filepath.Join(wd, "go.mod") && supportedTools(env) && validTarget(env) && env["GOFIPS140"] == "off"
	}
	return false
}

func validTarget(env map[string]string) bool {
	return env["GOOS"] != "" && env["GOARCH"] != "" && env["GOVERSION"] != "" &&
		(env["CGO_ENABLED"] == "0" || env["CGO_ENABLED"] == "1")
}

func supportedTools(env map[string]string) bool {
	return filepath.IsAbs(env["GOROOT"]) && filepath.IsAbs(env["GOTOOLDIR"]) && filepath.IsAbs(env["GOCACHE"]) &&
		env["GOCACHEPROG"] == "" && env["GODEBUG"] == "" && (env["GOWORK"] == "" || env["GOWORK"] == "off")
}

type moduleInfo struct {
	Main    bool
	Path    string
	Dir     string
	GoMod   string
	Replace jsontext.Value
	Error   jsontext.Value
}

func (m moduleInfo) valid() bool {
	return m.Path != "" && m.Error == nil && m.Replace == nil && (m.Dir == "" || filepath.IsAbs(m.Dir)) &&
		(m.GoMod == "" || filepath.IsAbs(m.GoMod))
}

func (m moduleInfo) independentOf(root string) bool {
	return m.valid() && !m.Main && !strings.HasPrefix(m.Path+"/", root+"/") && !strings.HasPrefix(root+"/", m.Path+"/")
}

func (d *inputDigest) dependencies(ctx context.Context, wd string) error {
	cmd := exec.CommandContext(ctx, "go", "list", "-m", "-mod=readonly", "-json", "all")
	cmd.Dir = wd
	cmd.Env = append(cmd.Environ(), "GOPROXY=off", "GONOPROXY=none")
	out, err := cmd.Output()
	if err != nil {
		return err
	}
	d.field(string(out))
	return d.moduleList(ctx, wd, out)
}

func (d *inputDigest) moduleList(ctx context.Context, wd string, out []byte) error {
	dec := jsontext.NewDecoder(bytes.NewReader(out))
	mainPath, err := decodeMainModule(dec, wd)
	if err != nil {
		return err
	}
	for {
		var m moduleInfo
		decodeErr := json.UnmarshalDecode(dec, &m)
		if errors.Is(decodeErr, io.EOF) {
			return nil
		}
		if decodeErr != nil || !m.independentOf(mainPath) {
			return errUnverified
		}
		if err := d.dependency(ctx, m); err != nil {
			return err
		}
	}
}

func decodeMainModule(dec *jsontext.Decoder, wd string) (string, error) {
	var main moduleInfo
	if err := json.UnmarshalDecode(dec, &main); err != nil || !main.valid() || !main.Main || main.Dir != wd {
		return "", errUnverified
	}
	return main.Path, nil
}

func (d *inputDigest) dependency(ctx context.Context, m moduleInfo) error {
	if m.GoMod != "" {
		if err := d.file(ctx, m.GoMod); err != nil {
			return err
		}
	}
	if m.Dir != "" {
		return d.installed(ctx, m.Dir)
	}
	return nil
}

func fingerprint(ctx context.Context, inv driver.Invocation) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	d := inputDigest{h: sha256.New()}
	d.field(inv.WorkDir)
	d.field(os.Getenv("PATH"))
	if err := d.toolchain(ctx, inv); err != nil {
		return sum, err
	}
	if err := d.dependencies(ctx, inv.WorkDir); err != nil {
		return sum, err
	}
	if err := d.module(ctx, inv.WorkDir); err != nil {
		return sum, err
	}
	d.h.Sum(sum[:0])
	return sum, ctx.Err()
}

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/gosuda/gglint/internal/config"
	"github.com/gosuda/gglint/internal/driver"
	"github.com/gosuda/gglint/internal/finding"
	"github.com/gosuda/gglint/internal/report"
	"github.com/gosuda/gglint/internal/rules"
)

type runOptions struct {
	configPath string
	mode       string
	format     string
	fix        bool
	newFromRev string
	patterns   []string
}

func parseRunFlags(args []string, stderr io.Writer) (runOptions, error) {
	opts := runOptions{format: report.FormatAgent}
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stringOption(fs, &opts.configPath, "config", "path of gglint.toml")
	stringOption(fs, &opts.mode, "mode", "basic, standard, or strict")
	stringOption(fs, &opts.format, "format", "agent, text, or json")
	fs.BoolVar(&opts.fix, "fix", false, "apply admitted fixes, refuse the rest with a message, then report what is left")
	stringOption(fs, &opts.newFromRev, "new-from-rev", "report only findings in lines changed since REV")
	if err := fs.Parse(args); err != nil {
		return runOptions{}, err
	}
	opts.patterns = fs.Args()
	if len(opts.patterns) == 0 {
		opts.patterns = []string{"./..."}
	}
	if !slices.Contains([]string{report.FormatAgent, report.FormatText, report.FormatJSON}, opts.format) {
		return runOptions{}, fmt.Errorf("unknown format %q (want agent, text, or json)", opts.format)
	}
	return opts, nil
}

// Validate every occurrence, including overrides followed by a valid value.
func stringOption(fs *flag.FlagSet, dst *string, name, usage string) {
	fs.Func(name, usage, func(value string) error {
		if value == "" {
			return errors.New("expected a nonempty value")
		}
		*dst = value
		return nil
	})
}

type session struct {
	opts      runOptions
	cfg       config.Config
	selected  []rules.Rule
	wd        string
	printed   string
	saveClean func() error
}

func newSession(args []string, wd string, stderr io.Writer) (session, error) {
	opts, err := parseRunFlags(args, stderr)
	if err != nil {
		return session{}, err
	}
	cfg, err := loadConfig(opts.configPath, opts.mode, wd)
	if err != nil {
		return session{}, err
	}
	selected, err := rules.Select(cfg)
	if err != nil {
		return session{}, err
	}
	return session{opts: opts, cfg: cfg, selected: selected, wd: wd, printed: printedConfigPath(cfg, wd)}, nil
}

func runCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	wd, err := os.Getwd()
	if err != nil {
		return fail(stderr, exitFailure, fmt.Errorf("internal: %w", err))
	}
	s, err := newSession(args, wd, stderr)
	if err != nil {
		return configFailure(stderr, err)
	}
	if s.printed != "" && say(stderr, "config %s", s.printed) != nil {
		return exitFailure
	}
	findings, err := s.lint(ctx, stderr)
	switch {
	case ctx.Err() != nil || errors.Is(err, context.Canceled):
		return fail(stderr, exitFailure, errors.New("interrupted"))
	case err == nil:
		return s.finish(ctx, stdout, stderr, findings)
	default:
		return fail(stderr, exitFailure, err)
	}
}

func (s *session) finish(ctx context.Context, stdout, stderr io.Writer, findings []finding.Finding) int {
	if err := report.Write(stdout, s.opts.format, s.cfg.Mode, s.printed, findings); err != nil {
		return fail(stderr, exitFailure, fmt.Errorf("internal: %w", err))
	}
	if ctx.Err() != nil {
		return fail(stderr, exitFailure, errors.New("interrupted"))
	}
	if len(findings) == 0 {
		return s.publishClean(stderr)
	}
	if s.opts.format == report.FormatText && say(stderr, "%d findings (mode %s)", len(findings), s.cfg.Mode) != nil {
		return exitFailure
	}
	return exitFindings
}

func (s *session) publishClean(stderr io.Writer) int {
	if s.saveClean != nil {
		if cacheErr := s.saveClean(); cacheErr != nil && say(stderr, "could not cache clean result: %v", cacheErr) != nil {
			return exitFailure
		}
	}
	return exitClean
}

func (s *session) lint(ctx context.Context, stderr io.Writer) ([]finding.Finding, error) {
	rev := s.opts.newFromRev
	if rev != "" {
		resolved, err := finding.ResolveRevision(ctx, s.wd, rev, s.opts.patterns...)
		if err != nil {
			return nil, err
		}
		rev = resolved
	}
	inv, err := s.invocation()
	if err != nil {
		return nil, fmt.Errorf("internal: %w", err)
	}
	if s.opts.fix {
		if fixErr := s.fix(ctx, inv, stderr); fixErr != nil {
			return nil, fixErr
		}
	}
	raw, err := s.vet(ctx, inv)
	if err != nil {
		return nil, err
	}
	for i := range raw {
		raw[i].Rule, raw[i].Check = rules.Token(raw[i].Rule, s.selected)
	}
	return finding.Prepare(ctx, raw, finding.Options{WorkDir: s.wd, Tests: s.cfg.Tests, NewFromRev: rev, AnalyzersFiltered: true})
}

// fix runs the fixer, surfaces every refused fix on stderr, and verifies the
// tree. A refused file is restored to its pre-fix bytes, so a refusal never
// leaves a partial write behind.
func (s *session) fix(ctx context.Context, inv driver.Invocation, stderr io.Writer) error {
	pre, err := driver.SnapshotPackages(ctx, inv)
	if err != nil {
		return fmt.Errorf("fix refused: %w", err)
	}
	defer func() { _ = pre.Close() }()
	result, fixErr := driver.Fix(ctx, inv)
	if fixErr != nil {
		result.Files = nil
	}
	violations, applyErr := driver.ApplyFixed(s.wd, pre, result.Files, s.cfg.Tests)
	for _, violation := range violations {
		result.Refusals = append(result.Refusals, driver.RefusalPrefix+violation.Path+": "+violation.Reason)
	}
	for _, r := range result.Refusals {
		if _, err := fmt.Fprintln(stderr, r); err != nil {
			return errors.Join(fixErr, applyErr, fmt.Errorf("internal: %w", err))
		}
	}
	return errors.Join(fixErr, applyErr)
}

func (s *session) invocation() (driver.Invocation, error) {
	exe, err := os.Executable()
	if err != nil {
		return driver.Invocation{}, err
	}
	configFile, err := writeResolvedConfig(s.cfg)
	if err != nil {
		return driver.Invocation{}, err
	}
	return driver.Invocation{
		Exe:        exe,
		ConfigFile: configFile,
		WorkDir:    s.wd,
		BuildTags:  s.cfg.BuildTags,
		Patterns:   s.opts.patterns,
	}, nil
}

func configFailure(stderr io.Writer, err error) int {
	if pathErr, ok := errors.AsType[*os.PathError](err); ok && !errors.Is(pathErr, os.ErrNotExist) {
		return fail(stderr, exitFailure, fmt.Errorf("internal: %w", err))
	}
	return fail(stderr, exitUsage, err)
}

func loadConfig(path, mode, wd string) (config.Config, error) {
	if path == "" {
		discovered, err := config.Discover(wd)
		if err != nil {
			return config.Config{}, err
		}
		path = discovered
	}
	return config.Load(path, wd, mode)
}

func printedConfigPath(cfg config.Config, wd string) string {
	if cfg.Path == "" {
		return ""
	}
	rel, err := filepath.Rel(wd, cfg.Path)
	if err != nil {
		return filepath.ToSlash(cfg.Path)
	}
	return filepath.ToSlash(rel)
}

func writeResolvedConfig(cfg config.Config) (string, error) {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cacheDir, "gglint")
	if mkdirErr := os.MkdirAll(dir, 0o750); mkdirErr != nil {
		return "", mkdirErr
	}
	data := cfg.Encode()
	sum := sha256.Sum256(data)
	path := filepath.Join(dir, "config-"+hex.EncodeToString(sum[:])+".json")
	cached, err := os.ReadFile(path)
	switch {
	case err == nil && bytes.Equal(cached, data):
		return path, nil
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return "", fmt.Errorf("read resolved config: %w", err)
	}
	return path, replaceFile(dir, path, data)
}

func replaceFile(dir, path string, data []byte) error {
	tmp, err := os.CreateTemp(dir, "config-*.tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return errors.Join(fmt.Errorf("write %s: %w", path, err), os.Remove(tmp.Name()))
	}
	return nil
}

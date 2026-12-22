package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"time"

	"github.com/gosuda/gglint/internal/selfupdate"
)

func updateCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		return fail(stderr, exitUsage, errors.New("usage: gglint update"))
	}
	exe, err := os.Executable()
	if err != nil {
		return fail(stderr, exitFailure, fmt.Errorf("update: %w", err))
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	res, err := selfupdate.Update(ctx, selfupdate.Config{
		Repo:    selfupdate.Repo,
		Current: moduleVersion(),
		Exe:     exe,
		GOOS:    runtime.GOOS,
		GOARCH:  runtime.GOARCH,
		Client:  http.DefaultClient,
		Verify:  selfupdate.Attested,
	})
	if err != nil {
		return fail(stderr, exitFailure, fmt.Errorf("update: %w", err))
	}
	msg := fmt.Sprintf("gglint %s is up to date (latest release %s)\n", res.From, res.To)
	if res.Updated {
		msg = fmt.Sprintf("gglint updated %s -> %s: %s\n", res.From, res.To, exe)
	}
	if _, err := io.WriteString(stdout, msg); err != nil {
		return fail(stderr, exitFailure, fmt.Errorf("internal: %w", err))
	}
	return exitClean
}

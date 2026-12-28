package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/gglint/internal/report"
)

type interruptReport struct{ cancel context.CancelFunc }

func (w interruptReport) Write(p []byte) (int, error) {
	w.cancel()
	return len(p), nil
}

func TestCleanResultCanceledWriterCannotPublish(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	path := filepath.Join(dir, "result")
	s := session{
		opts:      runOptions{format: report.FormatAgent},
		saveClean: func() error { return replaceFile(dir, path, []byte("completed")) },
	}
	var stderr strings.Builder
	code := s.finish(ctx, interruptReport{cancel}, &stderr, nil)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("canceled report published a result: %v", err)
	}
	if ctx.Err() == nil || code != exitFailure || !strings.Contains(stderr.String(), "interrupted") {
		t.Fatalf("cancellation during report: %v, exit %d, stderr %q", ctx.Err(), code, stderr.String())
	}
}

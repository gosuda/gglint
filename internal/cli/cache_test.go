package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/gglint/internal/config"
)

func TestRepairResolvedConfig(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("HOME", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LocalAppData", cache)
	cfg := config.Config{Mode: config.Strict, Tests: true}
	path, err := writeResolvedConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, stale := range [][]byte{[]byte("{"), (config.Config{Mode: config.Basic}).Encode()} {
		if writeErr := os.WriteFile(path, stale, 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
		var wg sync.WaitGroup
		for range 6 {
			wg.Go(func() {
				if got, writeErr := writeResolvedConfig(cfg); writeErr != nil || got != path {
					t.Errorf("repair: %q, %v", got, writeErr)
					return
				}
				if data, readErr := os.ReadFile(path); readErr != nil || !bytes.Equal(data, cfg.Encode()) {
					t.Errorf("cache after repair: %s, %v", data, readErr)
				}
			})
		}
		wg.Wait()
	}
	if files, readErr := os.ReadDir(filepath.Dir(path)); readErr != nil || len(files) != 1 {
		t.Fatalf("cache files %v, %v", files, readErr)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeResolvedConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) {
		t.Fatalf("replaced matching cache entry: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := writeResolvedConfig(cfg); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("expected read error for %s, got %v", path, err)
	}
}

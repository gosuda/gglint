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
	for _, key := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(key, cache)
	}
	cfg := config.Config{Mode: config.Strict, Tests: true}
	path, err := writeResolvedConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, stale := range [][]byte{[]byte("{"), (config.Config{Mode: config.Basic}).Encode()} {
		if err := os.WriteFile(path, stale, 0o600); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 6 {
			wg.Go(func() {
				if got, err := writeResolvedConfig(cfg); err != nil || got != path {
					t.Errorf("repair: %q, %v", got, err)
					return
				}
				if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, cfg.Encode()) {
					t.Errorf("cache after repair: %s, %v", data, err)
				}
			})
		}
		wg.Wait()
	}
	if files, err := os.ReadDir(filepath.Dir(path)); err != nil || len(files) != 1 {
		t.Fatalf("cache files %v, %v", files, err)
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

package cli_test

import (
	"strconv"
	"strings"
	"testing"
)

func TestStandaloneVetProbes(t *testing.T) {
	t.Parallel()
	for _, probe := range []string{"-flags", "-V=full"} {
		t.Run(probe, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			env := childEnv(t, dir)
			native := gglintEnv(t, dir, append(env, "GODEBUG="), "-flags", probe)
			if native.code != 0 || native.stdout == "" || native.stderr != "" {
				t.Fatalf("unitchecker %s: %+v", probe, native)
			}
			got := gglintEnv(t, dir, append(env, "GODEBUG=inittrace=1"), probe)
			if got.code != 0 || got.stdout != native.stdout {
				t.Fatalf("standalone %s: %+v, want %q", probe, got, native.stdout)
			}
			const budget = 4 << 20
			if n := initBytes(t, got.stderr); n > budget {
				t.Errorf("%s initialized %d bytes before replying, budget %d", probe, n, budget)
			}
		})
	}
}

func initBytes(t *testing.T, trace string) uint64 {
	t.Helper()
	var total uint64
	for line := range strings.SplitSeq(strings.TrimSpace(trace), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 11 || fields[0] != "init" || fields[8] != "bytes," {
			t.Fatalf("unexpected init trace: %q", line)
		}
		n, err := strconv.ParseUint(fields[7], 10, 64)
		if err != nil {
			t.Fatalf("init trace %q: %v", line, err)
		}
		total += n
	}
	t.Logf("package initialization: %d bytes", total)
	return total
}

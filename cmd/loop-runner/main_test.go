package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A drained runner exits non-zero, so a service that restarts only on failure starts it again
// (#284); other errors stay 1.
func TestExitCode(t *testing.T) {
	for _, c := range []struct {
		err  error
		want int
	}{
		{nil, 0},
		{errDrained, exitDrained},
		{fmt.Errorf("run: %w", errDrained), exitDrained},
		{errors.New("bad config"), 1},
	} {
		if got := exitCode(c.err); got != c.want {
			t.Errorf("exitCode(%v) = %d, want %d", c.err, got, c.want)
		}
	}
	if exitDrained == 0 {
		t.Fatal("a drain must not exit 0")
	}
}

// maestro-filter prints the flows for the changed screens plus smoke, and nothing (the whole
// suite) when it cannot read its files (#186).
func TestMaestroFilterCommand(t *testing.T) {
	dir := t.TempDir()
	cov, ch := filepath.Join(dir, "COVERAGE.md"), filepath.Join(dir, "changed.txt")
	os.WriteFile(cov, []byte("| Screen (src/screens/) | Status | Flow / reason |\n|---|---|---|\n| Settings/SignalAutomationsScreen | flow | signal-automations.yaml |\n"), 0o600)
	os.WriteFile(ch, []byte("app.json\nsrc/screens/Settings/SignalAutomationsScreen.tsx\n"), 0o600)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--coverage", cov, "--changed", ch}, "^(nav-tabs|signal-automations)$\n"},
		{[]string{"--coverage", cov, "--changed", ch, "--smoke", "a, b"}, "^(a|b|signal-automations)$\n"},
		{[]string{"--coverage", filepath.Join(dir, "missing"), "--changed", ch}, "\n"},
	} {
		var out, errOut strings.Builder
		if err := maestroFilter(c.args, &out, &errOut); err != nil || out.String() != c.want {
			t.Errorf("%v: %q (%v), want %q", c.args, out.String(), err, c.want)
		}
	}
}

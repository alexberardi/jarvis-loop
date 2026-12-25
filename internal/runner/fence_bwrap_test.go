//go:build !darwin

package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #139: ~/.maestro is writable in the fence whatever verify_writable says (Maestro writes
// ~/.maestro/deps at startup), and its install stays read-only.
func TestFenceMaestroWritableWithoutConfig(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	for _, d := range []string{".maestro/deps", ".maestro/bin"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r := &Runner{Cfg: &Config{WorkRoot: t.TempDir(), VerifyWritable: []string{filepath.Join(home, ".android")}}}
	cmd, err := r.fenceCommand(fenceSpec{dir: dir, script: "true", home: home})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(cmd.Args, " ")
	m := filepath.Join(home, ".maestro")
	for _, want := range []string{"--bind " + m + " " + m + " ", "--ro-bind " + m + "/bin " + m + "/bin "} {
		if !strings.Contains(args, want) {
			t.Errorf("want %q in %s", want, args)
		}
	}
}

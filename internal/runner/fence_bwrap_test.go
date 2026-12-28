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

// #165: ~/.cache/maestro (Maestro's logs) is writable in the fence too, and made if it is missing:
// ~/.cache is read-only there, so Maestro cannot make it itself on a runner it never ran on.
func TestFenceMaestroCacheWritable(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	r := &Runner{Cfg: &Config{WorkRoot: t.TempDir(), VerifyWritable: []string{filepath.Join(home, ".android")}}}
	cmd, err := r.fenceCommand(fenceSpec{dir: dir, script: "true", home: home})
	if err != nil {
		t.Fatal(err)
	}
	c := filepath.Join(home, ".cache", "maestro")
	if want := "--bind " + c + " " + c + " "; !strings.Contains(strings.Join(cmd.Args, " "), want) {
		t.Errorf("want %q in %s", want, strings.Join(cmd.Args, " "))
	}
}

// #251: a Readable file is bound after the masks, so a staging-journey run reads its env file
// inside the masked config dir and nothing else there.
func TestFenceReadableThroughMask(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	masked := filepath.Join(home, ".config", "loopcfg")
	os.MkdirAll(masked, 0o700)
	env := filepath.Join(masked, "google-journey.env")
	os.WriteFile(env, []byte("K=v"), 0o600)
	r := &Runner{Cfg: &Config{WorkRoot: t.TempDir(), VerifyMask: []string{masked}}}
	cmd, err := r.fenceCommand(fenceSpec{dir: dir, script: "true", home: home, o: fenceOpts{Readable: []string{env}}})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(cmd.Args, " ")
	mask, show := strings.Index(args, "--tmpfs "+masked+" "), strings.Index(args, "--ro-bind "+env+" "+env+" ")
	if mask < 0 || show < mask {
		t.Fatalf("want the mask, then the file bound read-only after it: %s", args)
	}
}

package runner

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/fakeclaude"
)

func TestMemoryLimit(t *testing.T) {
	const total = 32 << 30
	for _, c := range []struct {
		spec string
		want int64
		err  bool
	}{
		{"", 8 << 30, false},
		{"25%", 8 << 30, false},
		{"50%", 16 << 30, false},
		{"off", 0, false},
		{"8G", 8 << 30, false},
		{"512M", 512 << 20, false},
		{"512m", 512 << 20, false},
		{"1048576000", 1048576000, false},
		{"1T", 1 << 40, false},
		{"0%", 0, true},
		{"150%", 0, true},
		{"lots", 0, true},
		{"8GB", 0, true},
		{"1M", 0, true}, // under 64M
		{"-1G", 0, true},
	} {
		got, err := MemoryLimit(c.spec, total)
		if (err != nil) != c.err || got != c.want {
			t.Errorf("MemoryLimit(%q) = %d, %v; want %d, err %v", c.spec, got, err, c.want, c.err)
		}
	}
	if _, err := MemoryLimit("", 0); err == nil {
		t.Error("a percentage of an unknown total should be refused")
	}
}

// capRunner is a runner whose commands get limit; scopes says whether it may use systemd-run.
func capRunner(t *testing.T, limit int64, scopes bool) *Runner {
	r := &Runner{Cfg: &Config{WorkRoot: t.TempDir(), memLimit: limit}}
	if !scopes {
		r.memOnce.Do(func() {}) // never probe: the watchdog
	}
	return r
}

// hogCmd is the test binary as fake claude's memory hog of mb MB (it touches the memory, then
// waits 30 s to be killed).
func hogCmd(t *testing.T, mb string) *exec.Cmd {
	cmd := exec.Command(testBinary(t))
	cmd.Env = append(os.Environ(), "LOOP_TEST_AS=claude", "FAKE_CLAUDE_HOG="+mb)
	return cmd
}

// A command that grows past its limit is killed, and its stats say so: the harness error names
// the step and the peak.
func killedAtLimit(t *testing.T, r *Runner) {
	t.Helper()
	cmd := hogCmd(t, "400")
	if err := r.memCap(cmd); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("the hog was not killed; output:\n%s", out)
	}
	u, ok := memStats(cmd)
	if !ok || !u.OOM || u.Peak < 100<<20 || u.Limit != 128<<20 {
		t.Fatalf("stats %+v (ok %v), want an OOM kill with a peak near the 128 MiB limit; output:\n%s", u, ok, out)
	}
	e := u.err("verify \"unit tests\"")
	if !isOOM(e) || !strings.HasPrefix(e.Error(), "out of memory: verify \"unit tests\" peaked at ") || !strings.Contains(e.Error(), "(limit 128 MiB)") {
		t.Fatalf("error %v", e)
	}
	if left, _ := filepath.Glob(filepath.Join(r.Config().WorkRoot, "fence-tmp", "mem-*")); len(left) != 0 {
		t.Fatalf("stats files left: %v", left)
	}
}

func TestMemoryWatchdogKillsAtLimit(t *testing.T) {
	killedAtLimit(t, capRunner(t, 128<<20, false))
}

// The hard cap: a systemd user scope (only where systemd-run --user works, as on the dev box).
func TestMemoryScopeKillsAtLimit(t *testing.T) {
	r := capRunner(t, 128<<20, true)
	if !r.memScopes() {
		t.Skip("systemd-run --user does not work here")
	}
	killedAtLimit(t, r)
}

// Under the limit the command runs as before: its argv, stdin, exit code and output, and no OOM.
func TestMemoryCapKeepsTheCommand(t *testing.T) {
	r := capRunner(t, 1<<30, false)
	cmd := exec.Command("/bin/sh", "-c", `read x; echo "got $x $1"; exit 3`, "sh", "an arg")
	cmd.Stdin = strings.NewReader("brief\n")
	if err := r.memCap(cmd); err != nil {
		t.Fatal(err)
	}
	if err := r.memCap(cmd); err != nil { // a second cap is a no-op
		t.Fatal(err)
	}
	out, err := cmd.Output()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 || string(out) != "got brief an arg\n" {
		t.Fatalf("output %q, err %v", out, err)
	}
	if u, _ := memStats(cmd); u.OOM {
		t.Fatalf("stats %+v", u)
	}
	off := capRunner(t, 0, false)
	plain := exec.Command("/bin/true")
	off.memCap(plain)
	if len(plain.Args) != 1 {
		t.Fatalf("memory_max off should leave the command alone: %q", plain.Args)
	}
}

// A fenced command's environment has no user bus: systemd-run still gets XDG_RUNTIME_DIR and
// DBUS_SESSION_BUS_ADDRESS from the runner's, and the command inside the scope does not (#58: CI
// probed systemd-run with the runner's environment, then every fenced command failed without it).
func TestMemoryScopeGetsTheUserBus(t *testing.T) {
	bin := t.TempDir()
	stub := `#!/bin/sh
[ -n "$XDG_RUNTIME_DIR" ] && [ -n "$DBUS_SESSION_BUS_ADDRESS" ] || { echo "no user bus" >&2; exit 1; }
while [ "$1" != "--" ]; do shift; done; shift
exec "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "systemd-run"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	r := capRunner(t, 1<<30, true)
	r.Env = []string{"PATH=" + os.Getenv("PATH"), "XDG_RUNTIME_DIR=/run/user/1", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1/bus"}
	r.memOnce.Do(func() { r.memScope = true })
	cmd := exec.Command("/bin/sh", "-c", `echo "xdg=${XDG_RUNTIME_DIR-unset} bus=${DBUS_SESSION_BUS_ADDRESS-unset} keep=$KEEP"`)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "KEEP=yes"}
	if err := r.memCap(cmd); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != "xdg=unset bus=unset keep=yes\n" {
		t.Fatalf("output %q, err %v", out, err)
	}
}

// The wrappers' own tools (sed, mv, ps, awk, sleep) do not come from the command's PATH: a
// fenced command's PATH may hold only its toolchain (#58: CI's TestProbeGo, "mv: not found").
func TestMemoryCapToolsIgnoreTheCommandsPath(t *testing.T) {
	bin := t.TempDir()
	stub := "#!/bin/sh\nwhile [ \"$1\" != \"--\" ]; do shift; done; shift\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "systemd-run"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	for _, scopes := range []bool{false, true} {
		r := capRunner(t, 1<<30, false)
		r.memScope = scopes
		cmd := exec.Command("/bin/sh", "-c", `/bin/sleep 1.5; echo "path=$PATH"`)
		cmd.Env = []string{"PATH=" + t.TempDir()}
		if err := r.memCap(cmd); err != nil {
			t.Fatal(err)
		}
		out, err := cmd.CombinedOutput()
		if err != nil || string(out) != "path="+strings.TrimPrefix(cmd.Env[0], "PATH=")+"\n" {
			t.Fatalf("scopes %v: output %q, err %v", scopes, out, err)
		}
		if _, ok := memStats(cmd); !ok {
			t.Fatalf("scopes %v: no stats", scopes)
		}
	}
}

// The default caps are sized from the machine: a reserve of max(4 GiB, 20%) for the user, the
// rest for the harness and verify commands, and an agent session 25% but at least 8 GiB (an
// Android build), never above the harness's. The 16 GiB mini got 4 GiB before (#58) and every
// Android build was killed.
func TestDefaultMemoryCaps(t *testing.T) {
	for _, c := range []struct {
		total, agent, harness int64
	}{
		{16 << 30, 8 << 30, 12 << 30}, // the Mac mini
		{30 << 30, 8 << 30, 24 << 30}, // the dev box
		{64 << 30, 16 << 30, 64<<30 - 64<<30/5},
		{8 << 30, 4 << 30, 4 << 30},
		{4 << 30, 2 << 30, 2 << 30}, // a reserve past half the RAM leaves half
	} {
		a, h := DefaultMemoryCaps(c.total)
		if a != c.agent || h != c.harness {
			t.Errorf("%d GiB: agent %s harness %s, want %s %s", c.total>>30, mib(a), mib(h), mib(c.agent), mib(c.harness))
		}
	}
	for _, c := range []struct {
		spec  string
		total int64
		want  int64
	}{
		{"", 16 << 30, 12 << 30},
		{"", 0, 16 << 30}, // RAM unknown: the old default
		{"10G", 16 << 30, 10 << 30},
		{"off", 16 << 30, 0},
	} {
		if got, err := HarnessMemoryLimit(c.spec, c.total); err != nil || got != c.want {
			t.Errorf("HarnessMemoryLimit(%q, %d GiB) = %d, %v; want %d", c.spec, c.total>>30, got, err, c.want)
		}
	}
}

// harness_memory_max (#95): default sized from RAM, never below memory_max, off with memory_max off.
func TestHarnessMemoryLimit(t *testing.T) {
	total := totalMemory()
	if total <= 0 {
		t.Skip("total memory unknown here")
	}
	agent, harness := DefaultMemoryCaps(total)
	for _, c := range []struct {
		extra     string
		mem, hmem int64
	}{
		{``, agent, harness},
		{`"harness_memory_max":"12G",`, agent, max(12<<30, agent)},
		{`"memory_max":"25%",`, total / 4, max(harness, total/4)},
		{`"memory_max":"2G","harness_memory_max":"1G",`, 2 << 30, 2 << 30},
		{`"memory_max":"off",`, 0, 0},
	} {
		cfg, err := LoadConfig(writeCfg(t, strings.Replace(cfgBody, `"name"`, c.extra+`"name"`, 1), 0o600))
		if err != nil {
			t.Fatalf("%s: %v", c.extra, err)
		}
		// MemoryLimit rounds a percentage down to a MiB.
		if d := cfg.memLimit - c.mem; d > 1<<20 || d < -(1<<20) || cfg.harnessMemLimit-c.hmem > 1<<20 || c.hmem-cfg.harnessMemLimit > 1<<20 {
			t.Errorf("%s: memLimit %d harnessMemLimit %d, want %d %d", c.extra, cfg.memLimit, cfg.harnessMemLimit, c.mem, c.hmem)
		}
	}
	if _, err := LoadConfig(writeCfg(t, strings.Replace(cfgBody, `"name"`, `"harness_memory_max":"lots","name"`, 1), 0o600)); err == nil {
		t.Error("a bad harness_memory_max should be refused")
	}
}

// A BigMem fence (the harness's, a verify step's) carries harness_memory_max; any other fenced
// command (a proof, the regression) carries memory_max.
func TestFenceBigMemGetsTheHarnessLimit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the fake fence below stands in for bubblewrap")
	}
	g := newRig(t, fakeclaude.Good)
	g.r.memOnce.Do(func() {}) // the watchdog: its argv carries the limit in KiB
	g.r.Cfg.memLimit, g.r.Cfg.harnessMemLimit = 128<<20, 512<<20
	fake := filepath.Join(t.TempDir(), "bwrap")
	os.WriteFile(fake, []byte("#!/bin/sh\nexec true\n"), 0o755)
	g.r.Cfg.Bwrap = fake
	for _, c := range []struct {
		big  bool
		want string
	}{{false, "131072"}, {true, "524288"}} {
		cmd, err := g.r.fencedWith(t.TempDir(), "true", nil, fenceOpts{BigMem: c.big})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.Index(cmd.Args, memMarker)
		if i < 0 || cmd.Args[i+2] != c.want {
			t.Errorf("BigMem %v: args %q, want limit %s KiB", c.big, cmd.Args, c.want)
		}
	}
}

// Every harness command gets harness_memory_max (#95), on both of the session's branches: in
// the agent's worktree, and in a repo-scoped harness's own checkout beside it.
func TestHarnessSessionFenceIsBigMem(t *testing.T) {
	for _, s := range []*harnessSession{{dir: "/w", wt: "/w"}, {dir: "/h", wt: "/w"}} {
		if !s.fenceOpts().BigMem {
			t.Errorf("dir %s wt %s: the harness fence lost harness_memory_max", s.dir, s.wt)
		}
	}
}

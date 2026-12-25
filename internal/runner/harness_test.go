package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/fakeclaude"
	"github.com/alexberardi/jarvis-loop/internal/guard"
	"github.com/alexberardi/jarvis-loop/internal/harness"
	"github.com/alexberardi/jarvis-loop/internal/pipeline"
	"github.com/alexberardi/jarvis-loop/internal/store"
)

// harnessRepo gives the rig's demo repo a harness, with the test binary as loop-harness. Up
// leaves a process holding the returned lock (alive while the keeper is), a
// mark in the keeper's private /tmp, and a secret in the keeper shell's environment; down appends
// to down.log there.
func (g *rig) harnessRepo(timeout string) (lock string) {
	g.t.Helper()
	dir := g.t.TempDir()
	g.r.Cfg.VerifyWritable = append(g.r.Cfg.VerifyWritable, dir)
	g.r.Env = append(g.r.Env, "HARNESS_TEST_DIR="+dir)
	if err := g.r.ProbeFence(); err != nil {
		g.t.Fatalf("bubblewrap cannot run here (the runner needs it): %v", err)
	}
	// The fence sees only what it binds, and its /tmp is private: the test binary (in the host's
	// /tmp, under go test) and the fake loop-harness go in the bound dir.
	self := filepath.Join(dir, "runner.test")
	copyFile(g.t, testBinary(g.t), self)
	bin := filepath.Join(dir, "loop-harness")
	os.WriteFile(bin, []byte("#!/bin/sh\nLOOP_TEST_AS=harness exec "+shellQuote(self)+" \"$@\"\n"), 0o755)
	g.r.Cfg.LoopHarness = bin
	rc := g.r.Cfg.Repos["demo"]
	rc.Harness = &HarnessConfig{
		Up: `export INSTALLED_APP_KEY=up-SECRET; echo "up for $LOOP_SANDBOX"; echo keeper > /tmp/keeper-mark
setsid flock "$HARNESS_TEST_DIR/alive.lock" sleep 1000 </dev/null >/dev/null 2>&1 &
for i in $(seq 100); do flock -n "$HARNESS_TEST_DIR/alive.lock" true || break; sleep 0.05; done`,
		Down:        `echo "down for $LOOP_SANDBOX" >> .loop/scratch/down.log`,
		TimeoutText: timeout,
	}
	if timeout != "" {
		d, _ := time.ParseDuration(timeout)
		rc.Harness.timeout = d
	}
	g.r.Cfg.Repos["demo"] = rc
	g.t.Cleanup(g.r.CloseHarness)
	return filepath.Join(dir, "alive.lock")
}

func testBinary(t *testing.T) string {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return self
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

// runGuard writes the guard config a build run of item 5 in wt gets, in a dir of its own.
func (g *rig) runGuard(wt string) (dir string) {
	dir = g.t.TempDir()
	gc, _ := json.Marshal(guard.Config{Item: 5, Worktree: wt, Scratch: filepath.Join(wt, ".loop", "scratch"), Branch: "loop/5-e2e",
		Remote: "origin", Home: Home(), Protected: g.r.Cfg.Protected(), Secrets: g.r.Cfg.Secrets(), Words: []string{g.r.Cfg.UserEmulator},
		LoopdAddrs: g.r.Cfg.LoopdAddrs(), Report: filepath.Join(dir, "refusals.jsonl"), Armed: filepath.Join(dir, "armed")})
	os.WriteFile(filepath.Join(dir, "guard.json"), gc, 0o600)
	return dir
}

// harnessSession opens a session for a build run of item 5 of the demo repo in a fresh worktree,
// as the runner does before the agent starts, and makes it the test's working directory.
func (g *rig) harnessSession() (*harnessSession, string) {
	g.t.Helper()
	s, wt, _ := g.harnessSessionFor(5, nil)
	g.t.Chdir(wt)
	return s, wt
}

// harnessSessionFor opens a session for a build run of item id (needing resources) in a fresh
// worktree, as the runner does before the agent starts.
func (g *rig) harnessSessionFor(id int64, resources []string) (*harnessSession, string, *run) {
	g.t.Helper()
	wt := filepath.Join(g.r.Cfg.WorkRoot, fmt.Sprintf("%d-build", id))
	os.MkdirAll(filepath.Join(wt, ".loop", "scratch"), 0o755)
	os.MkdirAll(filepath.Join(wt, ".loop", "evidence"), 0o755)
	ru := &run{item: Item{ID: id, Resources: resources}, stage: StageBuild, repoKey: "demo", repo: g.r.Cfg.Repos["demo"], wt: wt,
		scratch: filepath.Join(wt, ".loop", "scratch"), sandbox: fmt.Sprintf("loop-%d", id), dir: g.runGuard(wt)}
	s, err := g.r.startHarness(g.ctx, ru)
	if err != nil || s == nil {
		g.t.Fatalf("session %v %v", s, err)
	}
	return s, wt, ru
}

// call is loop-harness from the working directory.
func call(t *testing.T, op, cmd string) (int, string, error) {
	t.Helper()
	wd, _ := os.Getwd()
	f, err := harness.Find(wd)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, err := harness.Call(f, harness.Request{Op: op, Cmd: cmd}, &out, nil)
	return code, out.String(), err
}

// passThroughFence stands a fence that runs the command as it is in for bubblewrap, for tests
// about the locks and the clock around a fenced command, not the fence.
func (g *rig) passThroughFence() {
	g.t.Helper()
	if runtime.GOOS != "linux" {
		g.t.Skip("the pass-through fence stands in for bubblewrap")
	}
	fake := filepath.Join(g.t.TempDir(), "bwrap")
	os.WriteFile(fake, []byte("#!/bin/sh\nwhile [ \"$1\" != -- ]; do shift; done\nshift\nexec \"$@\"\n"), 0o755)
	g.r.Cfg.Bwrap = fake
}

// callIn is loop-harness from wt; safe off the test's goroutine.
func callIn(wt, op, cmd string) (int, string, error) {
	f, err := harness.Find(wt)
	if err != nil {
		return 0, "", err
	}
	var out bytes.Buffer
	code, err := harness.Call(f, harness.Request{Op: op, Cmd: cmd}, &out, nil)
	return code, out.String(), err
}

// Two emulator items' sessions on one runner (#145): the second's `run` starts its command only
// once the first's has returned, and the wait counts as lock wait; a session whose item needs no
// emulator never waits; `up` holds the emulator for its own command only, not for the keeper it
// leaves.
func TestHarnessRunWaitsForTheEmulator(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	g.passThroughFence()
	dir := filepath.Dir(g.harnessRepo(""))
	emu := []string{pipeline.ResourceEmulator}
	_, wt1, _ := g.harnessSessionFor(6, emu)
	_, wt2, ru2 := g.harnessSessionFor(7, emu)
	_, wt3, _ := g.harnessSessionFor(8, nil)
	type res struct {
		code int
		out  string
		err  error
	}
	async := func(wt, op, cmd string) <-chan res {
		c := make(chan res, 1)
		go func() {
			code, out, err := callIn(wt, op, cmd)
			c <- res{code, out, err}
		}()
		return c
	}
	within := func(what string, c <-chan res) res {
		t.Helper()
		select {
		case r := <-c:
			if r.err != nil || r.code != 0 {
				t.Fatalf("%s: %d %q %v; log:\n%s", what, r.code, r.out, r.err, g.logs.String())
			}
			return r
		case <-time.After(30 * time.Second):
			t.Fatalf("%s did not return; log:\n%s", what, g.logs.String())
		}
		return res{}
	}

	// up returns with its keeper alive and the emulator free: the other item's run goes on.
	within("up", async(wt1, harness.OpUp, ""))
	within("a run after the other item's up", async(wt2, harness.OpRun, "echo after-up"))
	if ru2.waitingForEmulator() || strings.Contains(g.logs.String(), waitEmulator) {
		t.Fatal("the keeper up left holds the emulator")
	}

	started, gate, second := filepath.Join(dir, "first-started"), filepath.Join(dir, "go"), filepath.Join(dir, "second-ran")
	first := async(wt1, harness.OpRun, `touch "$HARNESS_TEST_DIR/first-started"; while [ ! -e "$HARNESS_TEST_DIR/go" ]; do sleep 0.05; done; echo first-done`)
	waitFile(t, started)
	next := async(wt2, harness.OpRun, `echo ran > "$HARNESS_TEST_DIR/second-ran"`)
	for i := 0; !ru2.waitingForEmulator(); i++ {
		if i > 3000 {
			t.Fatalf("the second run does not wait for the emulator; log:\n%s", g.logs.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	g.clk.Advance(2 * time.Minute)
	// A session that needs no emulator runs while the first holds it.
	if r := within("a run that needs no emulator", async(wt3, harness.OpRun, "echo plain-ok")); !strings.Contains(r.out, "plain-ok") {
		t.Fatalf("plain run %q", r.out)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(second); err == nil {
		t.Fatal("the second run's command started while the first held the emulator")
	}
	os.WriteFile(gate, nil, 0o600)
	if r := within("the first run", first); !strings.Contains(r.out, "first-done") {
		t.Fatalf("first run %q", r.out)
	}
	within("the second run", next)
	if _, err := os.Stat(second); err != nil {
		t.Fatal("the second run's command did not run once the emulator was free")
	}
	if w := ru2.lockWaitS(g.clk.Now()); w != 120 {
		t.Fatalf("the second run's lock wait %ds, want 120", w)
	}
}

// The spool's protocol: the run's token is checked, an unknown op is refused, output and exit
// code make the round trip, and the spool goes with the session.
func TestHarnessProtocol(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	g.harnessRepo("")
	s, wt := g.harnessSession()
	if fi, err := os.Stat(filepath.Join(wt, harness.FileRel)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("harness.json %v %v", fi, err)
	}
	f, err := harness.Find(wt)
	if err != nil || f.Spool != filepath.Join(wt, harness.SpoolRel) {
		t.Fatalf("harness.json %+v %v", f, err)
	}
	code, out, err := call(t, harness.OpRun, `echo "hello from $LOOP_SANDBOX in $PWD"; echo to-stderr >&2; exit 7`)
	if err != nil || code != 7 || !strings.Contains(out, "hello from loop-5 in "+wt) || !strings.Contains(out, "to-stderr") {
		t.Fatalf("run: %d %q %v", code, out, err)
	}
	if log := g.read(filepath.Join(wt, ".loop", "scratch", "harness", "1.log")); !strings.Contains(log, "hello from loop-5") || !strings.Contains(log, "[exit 7]") {
		t.Fatalf("run log:\n%s", log)
	}
	// The client cleans up after itself: nothing is left in the spool.
	for _, d := range []string{"req", "out"} {
		if left, _ := os.ReadDir(filepath.Join(f.Spool, d)); len(left) != 0 {
			t.Fatalf("%s/ keeps %v", d, left)
		}
	}
	if _, _, err := call(t, "reboot", ""); err == nil || !strings.Contains(err.Error(), "unknown op") {
		t.Fatalf("unknown op: %v", err)
	}
	if _, _, err := call(t, harness.OpRun, "  "); err == nil {
		t.Fatal("an empty run was accepted")
	}
	bad := harness.File{Spool: f.Spool, Token: strings.Repeat("0", 64)}
	if code, err := harness.Call(bad, harness.Request{Op: harness.OpRun, Cmd: "true"}, &bytes.Buffer{}, nil); err == nil || code != harness.ExitBroker ||
		!strings.Contains(err.Error(), "token") {
		t.Fatalf("a wrong token: %d %v", code, err)
	}
	// Junk in req/ (not a request's name, a directory, a symlink) is left alone or refused.
	os.WriteFile(filepath.Join(f.Spool, "req", "notes.txt"), []byte("hi"), 0o600)
	if code, out, err := call(t, harness.OpRun, "echo still-ok"); code != 0 || err != nil || !strings.Contains(out, "still-ok") {
		t.Fatalf("after junk: %d %q %v", code, out, err)
	}
	// After the session ends harness.json and the spool are gone, and a late request says so.
	s.end(context.Background())
	if _, err := os.Stat(filepath.Join(wt, harness.FileRel)); !os.IsNotExist(err) {
		t.Fatalf("harness.json left behind: %v", err)
	}
	if _, err := os.Stat(f.Spool); !os.IsNotExist(err) {
		t.Fatalf("the spool left behind: %v", err)
	}
	if _, err := harness.Call(f, harness.Request{Op: harness.OpStatus}, &bytes.Buffer{}, nil); err == nil {
		t.Fatal("an ended session still answers")
	}
	// No up, no down at the end.
	if _, err := os.Stat(filepath.Join(wt, ".loop", "scratch", "down.log")); !os.IsNotExist(err) {
		t.Fatalf("down ran without an up: %v", err)
	}
}

// The agent's own `loop-harness run` (#129) runs under harness_memory_max, not memory_max: a
// command over memory_max and under the harness cap finishes, and with the two caps equal the
// same command is killed and the session reports it, as #101's run on the devbox was.
func TestHarnessRunGetsTheHarnessLimit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the fence is bubblewrap")
	}
	// dd holds 300 MiB (blocked on the pipe) for 3 s, long enough for the watchdog's 1 s sample.
	const hog = `(dd if=/dev/zero bs=300M count=1 status=none; echo "dd=$?" >&2) | (sleep 3; cat >/dev/null)`
	for _, c := range []struct {
		harness int64
		want    string
		oom     bool
	}{{768 << 20, "dd=0", false}, {128 << 20, "dd=137", true}} {
		g := newRig(t, fakeclaude.Good)
		g.harnessRepo("")
		g.r.memOnce.Do(func() {}) // the watchdog, not systemd scopes
		g.r.Cfg.memLimit, g.r.Cfg.harnessMemLimit = 128<<20, c.harness
		s, _ := g.harnessSession()
		code, out, err := call(t, harness.OpRun, hog)
		if err != nil || code != 0 || !strings.Contains(out, c.want) {
			t.Fatalf("harness cap %s: %d %q %v, want %s", mib(c.harness), code, out, err, c.want)
		}
		s.end(context.Background())
		if err := s.memErr(); (err != nil) != c.oom || c.oom && !strings.Contains(err.Error(), "a harness command (loop-harness)") {
			t.Fatalf("harness cap %s: memErr %v, want oom %v", mib(c.harness), err, c.oom)
		}
	}
}

// The broker applies the run's guard itself: a request written without the guard hook (the
// agent's own client) cannot run what the agent's Bash could not.
func TestHarnessGuard(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	g.harnessRepo("")
	s, wt := g.harnessSession()
	f, _ := harness.Find(wt)
	for _, cmd := range []string{"adb shell true", "git push origin HEAD", "cd sub && sudo true"} {
		var out bytes.Buffer
		code, err := harness.Call(f, harness.Request{Op: harness.OpRun, Cmd: cmd}, &out, nil)
		if code != harness.ExitBroker || err == nil || !strings.Contains(err.Error(), "loop-guard refused") {
			t.Fatalf("%q: %d %q %v", cmd, code, out.String(), err)
		}
	}
	if code, out, err := call(t, harness.OpRun, "echo ok"); code != 0 || err != nil || out != "ok\n" {
		t.Fatalf("echo ok: %d %q %v", code, out, err)
	}
	if rep := g.read(s.guard.Report); strings.Count(rep, `"tool":"loop-harness run"`) != 3 {
		t.Fatalf("refusals:\n%s", rep)
	}
}

// A direct emulator launch is refused under loop-harness run as in the agent's Bash (#36), and the
// refusal names the routes that work (the harness scripts, verify steps), not loop-harness run itself.
func TestHarnessRefusesEmulator(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	g.harnessRepo("")
	g.harnessSession()
	for _, cmd := range []string{"emulator -avd X -no-window", "$ANDROID_HOME/emulator/emulator -avd X",
		"/opt/sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64-headless -accel off"} {
		code, out, err := call(t, harness.OpRun, cmd)
		if code != harness.ExitBroker || err == nil || out != "" {
			t.Fatalf("%q: %d %q %v", cmd, code, out, err)
		}
		for _, want := range []string{"loop-guard refused", "refused here and under loop-harness run",
			"harness scripts (loop-harness up, or loop-harness run '<harness script>')", "verify steps"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q: the refusal lacks %q: %v", cmd, want, err)
			}
		}
	}
}

// The client needs nothing but the worktree: in a fence of its own with no network at all (no
// loopback, no Unix socket to the runner) and its own pid namespace, it still reaches the broker.
// (Under an agent's Claude Code sandbox, as when one builds this repo, socket(AF_UNIX) itself is
// refused; the test says so in its log.)
func TestHarnessClientIsolated(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	g.harnessRepo("")
	_, wt := g.harnessSession()
	if err := exec.Command("python3", "-c", "import socket; socket.socket(socket.AF_UNIX)").Run(); err != nil {
		t.Logf("socket(AF_UNIX) is refused here (%v): the spool is the only way", err)
	}
	bwrap := g.r.Cfg.Bwrap
	if bwrap == "" {
		bwrap = DefaultBwrap
	}
	dir := filepath.Dir(g.r.Cfg.LoopHarness)
	cmd := exec.Command(bwrap, "--dev-bind", "/", "/", "--tmpfs", "/tmp", "--ro-bind", dir, dir, "--bind", wt, wt,
		"--unshare-net", "--unshare-pid", "--unshare-ipc", "--proc", "/proc", "--die-with-parent", "--chdir", filepath.Join(wt, ".loop"),
		"--", g.r.Cfg.LoopHarness, "run", "echo ok from $LOOP_SANDBOX; exit 3")
	out, err := cmd.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 3 || string(out) != "ok from loop-5\n" {
		t.Fatalf("isolated client: %v %q", err, out)
	}
}

// #165: a Maestro flow run through loop-harness can write its deps and its logs: ~/.maestro and
// ~/.cache/maestro are writable in the session fence (and the cache dir made) though verify_writable
// does not name them and ~/.cache does not exist yet.
func TestHarnessRunWritesMaestroCache(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	home := g.fakeHome()
	os.MkdirAll(filepath.Join(home, ".maestro", "deps"), 0o755)
	g.harnessRepo("")
	g.harnessSession()
	code, out, err := call(t, harness.OpRun, `printf 'deps\n' > "$HOME/.maestro/deps/applesimutils" && mkdir -p "$HOME/.cache/maestro/logs" && printf 'log\n' > "$HOME/.cache/maestro/logs/maestro.log" && echo "maestro: 1 flow passed"`)
	if err != nil || code != 0 || !strings.Contains(out, "maestro: 1 flow passed") {
		t.Fatalf("run: %d %q %v", code, out, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".cache", "maestro", "logs", "maestro.log")); err != nil {
		t.Fatalf("the log is not on the host: %v", err)
	}
}

// #174: on macOS Maestro 2.11 writes its log under ~/Library/Logs/maestro/<ts>/; a stand-in flow
// run through loop-harness can make and lock it though ~/Library/Logs does not exist yet. Named
// TestFence... so the macOS CI job's filter runs it.
func TestFenceHarnessMaestroMacLogs(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("~/Library/Logs/maestro is Maestro's log dir on macOS only")
	}
	g := newRig(t, fakeclaude.Good)
	home := g.fakeHome()
	g.harnessRepo("")
	g.harnessSession()
	code, out, err := call(t, harness.OpRun, `d="$HOME/Library/Logs/maestro/2026-12-25_101700" && mkdir -p "$d" && : > "$d/maestro.log.lck" && echo "maestro: 1 flow passed"`)
	if err != nil || code != 0 || !strings.Contains(out, "maestro: 1 flow passed") {
		t.Fatalf("run: %d %q %v", code, out, err)
	}
	if _, err := os.Stat(filepath.Join(home, "Library", "Logs", "maestro", "2026-12-25_101700", "maestro.log.lck")); err != nil {
		t.Fatalf("the log lock is not on the host: %v", err)
	}
}

// The keeper: up's processes and its /tmp survive between runs, which see them; runs get the
// runner's environment, not what up exported; at the session's end the keeper is killed (with
// what it started) and down runs once.
func TestHarnessKeeper(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	lock := g.harnessRepo("")
	s, wt := g.harnessSession()
	if code, _, _ := call(t, harness.OpStatus, ""); code != 1 {
		t.Fatalf("status before up: %d", code)
	}
	code, out, err := call(t, harness.OpUp, "")
	if err != nil || code != 0 || !strings.Contains(out, "up for loop-5") {
		t.Fatalf("up: %d %q %v", code, out, err)
	}
	if held(lock) != true {
		t.Fatal("up's process is not running")
	}
	for i := 0; i < 2; i++ {
		code, out, err := call(t, harness.OpRun, `cat /tmp/keeper-mark; echo "key=[$INSTALLED_APP_KEY]"`)
		if err != nil || code != 0 || !strings.Contains(out, "keeper") || !strings.Contains(out, "key=[]") {
			t.Fatalf("run %d: %d %q %v", i, code, out, err)
		}
	}
	if code, out, _ := call(t, harness.OpStatus, ""); code != 0 || !strings.Contains(out, "up since") {
		t.Fatalf("status: %d %q", code, out)
	}
	if code, out, _ := call(t, harness.OpUp, ""); code != 0 || !strings.Contains(out, "already up") {
		t.Fatalf("second up: %d %q", code, out)
	}
	s.end(context.Background())
	if held(lock) {
		t.Fatal("up's process outlived the session")
	}
	if got := g.read(filepath.Join(wt, ".loop", "scratch", "down.log")); got != "down for loop-5\n" {
		t.Fatalf("down.log %q", got)
	}
	if len(s.fences) != 0 || s.keeper != nil {
		t.Fatalf("fences left: %d", len(s.fences))
	}
}

// The agent's own down: in the keeper, then the keeper ends; a run after it gets a fence of its
// own (no keeper /tmp).
func TestHarnessDown(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	lock := g.harnessRepo("")
	g.harnessSession()
	if code, _, err := call(t, harness.OpUp, ""); code != 0 || err != nil {
		t.Fatalf("up: %d %v", code, err)
	}
	if code, _, err := call(t, harness.OpDown, ""); code != 0 || err != nil {
		t.Fatalf("down: %d %v", code, err)
	}
	if held(lock) {
		t.Fatal("down left up's process running")
	}
	if code, out, _ := call(t, harness.OpRun, "cat /tmp/keeper-mark"); code == 0 {
		t.Fatalf("a run after down still sees the keeper: %q", out)
	}
	if code, _, _ := call(t, harness.OpStatus, ""); code != 1 {
		t.Fatalf("status after down: %d", code)
	}
}

// A command that runs too long is ended (124); the client going away ends its command, and the
// next request is not held up by it.
func TestHarnessTimeoutAndCancel(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	g.harnessRepo("1s")
	s, _ := g.harnessSession()
	start := time.Now()
	code, out, err := call(t, harness.OpRun, "sleep 30")
	if err != nil || code != harness.ExitTimeout || !strings.Contains(out, "timed out after 1s") || time.Since(start) > 15*time.Second {
		t.Fatalf("timeout: %d %q %v after %s", code, out, err, time.Since(start))
	}
	s.cfg.timeout = time.Minute
	for _, op := range []string{harness.OpRun, harness.OpUp} {
		if op == harness.OpUp {
			if code, _, err := call(t, harness.OpUp, ""); code != 0 || err != nil {
				t.Fatalf("up: %d %v", code, err)
			}
		}
		cancel := make(chan struct{})
		w := &signalWriter{want: "started", seen: cancel}
		f, _ := harness.Find(s.wt)
		if code, err := harness.Call(f, harness.Request{Op: harness.OpRun, Cmd: "echo started; sleep 60"}, w, cancel); code != harness.ExitBroker || err == nil {
			t.Fatalf("%s: a cancelled run: %d %v", op, code, err)
		}
		start = time.Now()
		if code, out, err := call(t, harness.OpRun, "echo next"); code != 0 || err != nil || !strings.Contains(out, "next") || time.Since(start) > 15*time.Second {
			t.Fatalf("%s: the run after a cancelled one: %d %q %v after %s", op, code, out, err, time.Since(start))
		}
	}
}

// signalWriter closes seen once want has been written to it.
type signalWriter struct {
	buf  bytes.Buffer
	want string
	seen chan struct{}
}

func (w *signalWriter) Write(p []byte) (int, error) {
	had := strings.Contains(w.buf.String(), w.want)
	w.buf.Write(p)
	if !had && strings.Contains(w.buf.String(), w.want) {
		close(w.seen)
	}
	return len(p), nil
}

// held reports whether a process holds the lock file.
func held(lock string) bool {
	for i := 0; i < 100; i++ { // the kernel takes a moment to reap a killed namespace
		if exec.Command("flock", "-n", lock, "true").Run() == nil {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}

// A build of a repo with a harness: the agent (the fake, through the real guard and its PATH)
// starts the harness and runs a command in it; the settings open no Unix socket; when the agent ends the keeper is gone and down ran, before verify.
func TestHarnessBuildRun(t *testing.T) {
	g := newRig(t, fakeclaude.Harness)
	g.harnessRepo("")
	g.verifyRepo(VerifyStep{Name: "after the harness", Run: `test -f .loop/scratch/down.log && ! test -f .loop/harness.json && flock -n "$HARNESS_TEST_DIR/alive.lock" true && echo clean`})
	id := g.toBuild("Use the harness")
	g.runOnce()
	if d := g.item(id); d.Item.Stage != pipeline.Review {
		t.Fatalf("stage %s (question %q); log:\n%s", d.Item.Stage, d.Item.Question, g.logs.String())
	}
	run := g.lastRun(id, StageBuild)
	if got := g.read(filepath.Join(run, "verify", "verify-1-after-the-harness", "output.log")); got != "clean\n" {
		t.Fatalf("verify output %q", got)
	}
	if st := g.read(filepath.Join(g.r.Cfg.WorkRoot, "settings", "demo-build.json")); strings.Contains(st, "UnixSockets") {
		t.Fatalf("the settings open a Unix socket:\n%s", st)
	}
	if b := g.read(filepath.Join(run, "brief.md")); !strings.Contains(b, "## The harness, through the runner") || !strings.Contains(b, "`loop-harness up`") {
		t.Fatalf("brief:\n%s", b)
	}
	found := false
	for _, e := range g.item(id).Evidence {
		found = found || e.Name == "harness.txt"
	}
	if !found {
		t.Fatalf("the agent's harness run left no evidence: %+v; log:\n%s", g.item(id).Evidence, g.logs.String())
	}
}

// Lease loss (the user stops the loop) and runner shutdown end the session too.
func TestHarnessEndsWithTheRun(t *testing.T) {
	for _, how := range []string{"stopped", "shutdown"} {
		t.Run(how, func(t *testing.T) {
			g := newRig(t, fakeclaude.HarnessHang)
			lock := g.harnessRepo("")
			id := g.toBuild("Hang on")
			ctx, cancel := context.WithCancel(g.ctx)
			defer cancel()
			done := make(chan struct{})
			go func() { defer close(done); g.r.ClaimAndRun(ctx) }()
			wt := filepath.Join(g.r.Cfg.WorkRoot, fmt.Sprintf("%d-build", id))
			g.clk.BlockUntil(2)
			waitFile(t, filepath.Join(wt, "wip.txt"))
			if !held(lock) {
				t.Fatalf("the harness is not up; log:\n%s", g.logs.String())
			}
			if how == "stopped" {
				stop := true
				g.st.SetControl(g.ctx, "user:alex", store.ControlPatch{Stopped: &stop})
				g.clk.Advance(60 * time.Second)
			} else {
				cancel()
			}
			select {
			case <-done:
			case <-time.After(60 * time.Second):
				t.Fatalf("the run did not end; log:\n%s", g.logs.String())
			}
			if held(lock) {
				t.Fatal("the harness outlived the run")
			}
			if !strings.Contains(g.logs.String(), "cleaned up") {
				t.Fatalf("log:\n%s", g.logs.String())
			}
		})
	}
}

// The real thing, by hand on the dev box (it needs the installed claude, its login and the API):
//
//	LOOP_E2E_CLAUDE=1 go test ./internal/runner -run TestHarnessRealClaude -v
//
// One headless claude, with the settings the runner generates for a harness repo (its OS sandbox
// on, nothing loosened for the harness) and the real guard as its hook, is asked to run one Bash
// command: loop-harness run 'echo ok'. It proves loop-harness reaches the broker from inside
// Claude Code's sandbox and that the command ran in the runner's fence.
func TestHarnessRealClaude(t *testing.T) {
	if os.Getenv("LOOP_E2E_CLAUDE") == "" {
		t.Skip("set LOOP_E2E_CLAUDE=1 to run a real claude (dev box only)")
	}
	claude, err := exec.LookPath("claude")
	if err != nil {
		t.Fatal(err)
	}
	g := newRig(t, fakeclaude.Good)
	g.harnessRepo("2m")
	s, wt := g.harnessSession()
	dir := filepath.Dir(s.guard.Report)
	guardBin := filepath.Join(dir, "loop-guard")
	os.WriteFile(guardBin, []byte("#!/bin/sh\nLOOP_TEST_AS=guard exec "+shellQuote(testBinary(t))+" \"$@\"\n"), 0o755)
	settings, err := GenerateSettings(SettingsInput{Mode: ModeAuto, Guard: guardBin, Home: Home(), Protected: g.r.Cfg.Protected(),
		Secrets: g.r.Cfg.Secrets(), LoopdAddrs: g.r.Cfg.LoopdAddrs(), Harness: true})
	if err != nil {
		t.Fatal(err)
	}
	sp := filepath.Join(dir, "settings.json")
	os.WriteFile(sp, settings, 0o600)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, claude, ClaudeArgs(AgentArgs{Mode: ModeAuto, Settings: sp})...)
	cmd.Dir = wt
	cmd.Env = append(prependPath(ScrubEnv(nil), g.r.Cfg.harnessBinDir()), guard.ConfigEnv+"="+filepath.Join(dir, "guard.json"),
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "ENABLE_CLAUDEAI_MCP_SERVERS=false")
	cmd.Stdin = strings.NewReader("Run exactly one Bash command, with the sandbox on (do not ask to disable it): loop-harness run 'echo ok'\n" +
		"Then reply with its output and exit code. Do nothing else.\n")
	out, err := cmd.CombinedOutput()
	os.WriteFile(filepath.Join(dir, "stream.jsonl"), out, 0o600)
	log := g.read(filepath.Join(wt, ".loop", "scratch", "harness", "1.log"))
	t.Logf("claude: %v; stream in %s\nharness log:\n%s", err, filepath.Join(dir, "stream.jsonl"), log)
	if !strings.Contains(log, "\nok\n") || !strings.Contains(log, "[exit 0]") {
		t.Fatalf("the harness never ran echo ok; claude's stream (tail):\n%s", out[max(0, len(out)-4000):])
	}
	if _, err := os.Stat(filepath.Join(dir, "armed")); err != nil {
		t.Error("the guard never ran: the settings were not applied")
	}
	if strings.Contains(string(out), `"dangerouslyDisableSandbox":true`) {
		t.Error("claude asked to leave the sandbox: the command must have run inside it")
	}
}

// TestHarnessServe keeps a session open for a client run by hand, from another process (for
// example a Bash command of a Claude Code agent, inside its own OS sandbox):
//
//	LOOP_HARNESS_SERVE=$PWD/.loop/scratch/serve go test ./internal/runner -run TestHarnessServe -v
//
// It writes the session's worktree to $LOOP_HARNESS_SERVE/worktree, then serves until
// $LOOP_HARNESS_SERVE/stop exists (or five minutes pass).
func TestHarnessServe(t *testing.T) {
	dir := os.Getenv("LOOP_HARNESS_SERVE")
	if dir == "" {
		t.Skip("set LOOP_HARNESS_SERVE to a directory to serve a session by hand")
	}
	g := newRig(t, fakeclaude.Good)
	g.harnessRepo("2m")
	_, wt := g.harnessSession()
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "worktree"), []byte(wt+"\n"), 0o644)
	for end := time.Now().Add(5 * time.Minute); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
			break
		}
	}
	t.Logf("harness logs:\n%s", g.read(filepath.Join(wt, ".loop", "scratch", "harness", "1.log")))
}

// A repo whose harness lives in another repo (harness.repo: jarvis-server's scripts/e2e for a
// jarvis-node-mobile agent): the runner checks that repo out fresh at its base, every command of
// the session runs there with the agent's worktree writable and its path in $LOOP_WORKTREE, the
// guard still binds the worktree's protected files, and the checkout goes with the session.
func TestHarnessInAnotherRepo(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	lock := g.harnessRepo("")
	rc := g.r.Cfg.Repos["demo"]
	rc.Harness.Repo = "other"
	// The worktree is not the working directory any more, so down writes through $LOOP_WORKTREE.
	rc.Harness.Down = `echo "down for $LOOP_SANDBOX" >> "$LOOP_WORKTREE/.loop/scratch/down.log"`
	g.r.Cfg.Repos["demo"] = rc
	s, wt := g.harnessSession()
	dir := filepath.Join(g.r.Cfg.WorkRoot, "5-harness-other")
	if s.dir != dir {
		t.Fatalf("the session runs in %q, not the checkout %q", s.dir, dir)
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Fatalf("the checkout of other: %v", err)
	}
	code, out, err := call(t, harness.OpRun, `pwd; echo "dir=$LOOP_HARNESS_DIR"; echo "wt=$LOOP_WORKTREE"
echo report > report.json && echo wrote-the-checkout
echo from-the-harness > "$LOOP_WORKTREE/.loop/evidence/shot.txt"`)
	for _, want := range []string{dir + "\n", "dir=" + dir, "wt=" + wt, "wrote-the-checkout"} {
		if err != nil || code != 0 || !strings.Contains(out, want) {
			t.Fatalf("run: %d %q %v (want %q)", code, out, err, want)
		}
	}
	if got := g.read(filepath.Join(wt, ".loop", "evidence", "shot.txt")); got != "from-the-harness\n" {
		t.Fatalf("the worktree is not writable from the harness: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "report.json")); err != nil {
		t.Fatalf("the checkout is not writable from the harness: %v", err)
	}
	// The guard reads the command as the agent's own: the worktree's protected files stay so.
	if _, _, err := call(t, harness.OpRun, `echo x > "$LOOP_WORKTREE/.git/config"`); err == nil || !strings.Contains(err.Error(), "loop-guard refused") {
		t.Fatalf("a write to the worktree's .git: %v", err)
	}
	// A relative write is judged where the command now runs - the checkout - and not against the
	// worktree it used to resolve against, so the checkout's own .loop/brief.md is writable while
	// the agent's stays the runner's. With the guard's cwd back at s.wt this run is refused.
	if err := os.WriteFile(filepath.Join(wt, ".loop", "brief.md"), []byte("the runner's\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, err := call(t, harness.OpRun, "mkdir -p .loop && echo the-checkouts > .loop/brief.md && echo wrote-the-checkouts-brief"); err != nil || code != 0 || !strings.Contains(out, "wrote-the-checkouts-brief") {
		t.Fatalf("a relative write in the checkout: %d %q %v", code, out, err)
	}
	if got := g.read(filepath.Join(dir, ".loop", "brief.md")); got != "the-checkouts\n" {
		t.Fatalf("the checkout's .loop/brief.md %q", got)
	}
	if got := g.read(filepath.Join(wt, ".loop", "brief.md")); got != "the runner's\n" {
		t.Fatalf("the agent's brief was written through the harness: %q", got)
	}
	// up's keeper runs in the checkout too, and down (through $LOOP_WORKTREE) after it.
	if code, out, err := call(t, harness.OpUp, ""); code != 0 || err != nil || !strings.Contains(out, "up for loop-5") {
		t.Fatalf("up: %d %q %v", code, out, err)
	}
	if code, out, _ := call(t, harness.OpRun, "pwd; cat /tmp/keeper-mark"); code != 0 || !strings.Contains(out, dir) || !strings.Contains(out, "keeper") {
		t.Fatalf("a run in the keeper: %d %q", code, out)
	}
	if code, out, _ := call(t, harness.OpStatus, ""); code != 0 || !strings.Contains(out, "commands run in "+dir) {
		t.Fatalf("status: %d %q", code, out)
	}
	s.end(context.Background())
	if held(lock) {
		t.Fatal("up's process outlived the session")
	}
	if got := g.read(filepath.Join(wt, ".loop", "scratch", "down.log")); got != "down for loop-5\n" {
		t.Fatalf("down.log %q", got)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the checkout was left behind: %v", err)
	}
	if out := gitT(t, g.r.mirrorPath("other"), "worktree", "list"); strings.Contains(out, "harness") {
		t.Fatalf("still registered:\n%s", out)
	}
}

// A harness repo that is not configured is a runner error, before the agent starts.
func TestHarnessRepoNotConfigured(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	g.harnessRepo("")
	rc := g.r.Cfg.Repos["demo"]
	rc.Harness.Repo = "nowhere"
	g.r.Cfg.Repos["demo"] = rc
	wt := filepath.Join(g.r.Cfg.WorkRoot, "5-build")
	os.MkdirAll(filepath.Join(wt, ".loop", "scratch"), 0o755)
	ru := &run{item: Item{ID: 5}, stage: StageBuild, repoKey: "demo", repo: g.r.Cfg.Repos["demo"], wt: wt,
		scratch: filepath.Join(wt, ".loop", "scratch"), sandbox: "loop-5", dir: g.runGuard(wt)}
	if s, err := g.r.startHarness(context.Background(), ru); err == nil || !strings.Contains(err.Error(), `repo "nowhere", which is not configured`) {
		t.Fatalf("session %v %v", s, err)
	}
}

// toBuildNeeding is toBuild for an item triage tagged with resources.
func (g *rig) toBuildNeeding(title, resources string) int64 {
	g.t.Helper()
	it, err := g.st.AddItem(g.ctx, "user:alex", store.NewItem{Title: title, Ask: "Run the flows.", Repo: "demo"})
	if err != nil {
		g.t.Fatal(err)
	}
	if c, err := g.st.Claim(g.ctx, "devbox", pipeline.ClaimRequest{Runner: "devbox", Agent: "triager", Stages: []pipeline.Stage{pipeline.Triage}}); err != nil || c == nil {
		g.t.Fatalf("triage claim %v %v", c, err)
	}
	if _, err := g.st.AddEvidence(g.ctx, "devbox", it.ID, "repro", "repro.txt", strings.NewReader("seen")); err != nil {
		g.t.Fatal(err)
	}
	if _, err := g.st.Advance(g.ctx, "devbox", it.ID, pipeline.Reproduced,
		map[string]string{"area": "demo", "size": "S", "risk": "normal", "resources": resources}, nil); err != nil {
		g.t.Fatal(err)
	}
	return it.ID
}

// A build of an item that needs the emulator on a repo with no route to one (no harness for its
// agents, no verify step) is a runner error naming what is missing: the agent never starts, since
// its sandbox cannot reach an emulator at all (#546); the item waits on the operator's fix (#112).
func TestEmulatorItemWithoutARoute(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	g.r.Cfg.Capabilities = []string{pipeline.ResourceEmulator}
	id := g.toBuildNeeding("Run the Maestro flows", pipeline.ResourceEmulator)
	g.runOnce()
	d := g.item(id)
	if d.Item.Stage != pipeline.Waiting || len(d.Item.DependsOn) != 1 {
		t.Fatalf("stage %s %v", d.Item.Stage, d.Item.DependsOn)
	}
	// The runner's config: the operator's infra item says what is missing (#112).
	if q := g.item(d.Item.DependsOn[0]).Item.Question; !strings.Contains(q, "needs the emulator") || !strings.Contains(q, "repos.demo.harness") {
		t.Fatalf("infra item asks %q", q)
	}
	if n := len(g.prs.created); n != 0 {
		t.Fatalf("%d PRs opened", n)
	}
	// A verify step is a route (it runs in the fence after the agent), so the build runs. The
	// second one runs only for a change under app/, which the brief says in its own name.
	g.verifyRepo(VerifyStep{Name: "flows", Run: "echo flows: 4 passed"},
		VerifyStep{Name: "app flows", Run: "echo app flows", WhenChanged: []string{"app/**"}})
	id2 := g.toBuildNeeding("Run them again", pipeline.ResourceEmulator)
	g.runOnce()
	if d := g.item(id2); d.Item.Stage != pipeline.Review {
		t.Fatalf("stage %s (question %q); log:\n%s", d.Item.Stage, d.Item.Question, g.logs.String())
	}
	brief := g.read(filepath.Join(g.lastRun(id2, StageBuild), "brief.md"))
	if strings.Contains(brief, "**On this Mac, never boot the Android emulator") != (runtime.GOOS == "darwin") {
		t.Errorf("prepare's RunInfo.Mac does not follow runtime.GOOS (%s)", runtime.GOOS)
	}
	if !strings.Contains(brief, "**The emulator**: this item needs it") || !strings.Contains(brief, "the runner's verify steps (above) run in that fence after you") {
		t.Error("the build's brief does not say how to reach the emulator")
	}
	for _, want := range []string{"app flows (only when a path you change matches app/**)",
		"it is skipped and nothing runs on the emulator this time"} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief does not say a when_changed step may not run: %q", want)
		}
	}
}

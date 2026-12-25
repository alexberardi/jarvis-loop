package runner

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/fakeclaude"
	"github.com/alexberardi/jarvis-loop/internal/harness"
	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// fakeHome makes a home with the secrets the fence must hide, and points the rig's commands at it.
func (g *rig) fakeHome() string {
	g.t.Helper()
	home := filepath.Join(g.t.TempDir(), "home")
	for p, body := range map[string]string{
		".config/gh/hosts.yml":                          "github.com:\n  oauth_token: gho_SECRETPUSHTOKEN\n",
		".ssh/id_ed25519":                               "PRIVATE KEY\n",
		".config/jarvis-loop/tokens":                    "loopd-token\trunner\tdevbox\n",
		".config/jarvis-harness/slack.env":              "SLACK_BOT_TOKEN=xoxb-SECRET\n",
		".config/jarvis-harness/installed.env":          "INSTALLED_APP_ID=app\n",
		".config/jarvis-harness/orchestrator-slack.env": "SLACK_BOT_TOKEN=xoxb-ORCHSECRET\n",
		".git-credentials":                              "https://u:SECRET@github.com\n",
		".local/share/jarvis-loop/loop.db":              "db\n",
	} {
		f := filepath.Join(home, p)
		os.MkdirAll(filepath.Dir(f), 0o700)
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			g.t.Fatal(err)
		}
	}
	cfg := filepath.Join(g.t.TempDir(), "runner.json")
	os.WriteFile(cfg, []byte(`{"token":"runner-token-SECRET"}`), 0o600)
	g.r.Cfg.path = cfg
	g.r.Cfg.VerifyMask = append(DefaultVerifyMask(home), cfg)
	var env []string
	for _, kv := range g.r.Env {
		if !strings.HasPrefix(kv, "HOME=") {
			env = append(env, kv)
		}
	}
	g.r.Env = append(env, "HOME="+home, "GH_TOKEN=gh-env-SECRET", "GITHUB_TOKEN=github-env-SECRET", "MY_API_KEY=key-SECRET",
		"AWS_SECRET=aws-SECRET", "SSH_AUTH_SOCK=/run/agent.sock", "GIT_ASKPASS=/bin/askpass", "PLAIN_VAR=kept")
	return home
}

// Setup and verify run the agent's code outside the agent's sandbox, so the runner fences them
// with bubblewrap (sandbox-exec on macOS): the credential files are masked, secrets are not in the environment, git has
// no credential helper, and loopback still works (the harness, the emulator and the LLM tap).
func TestFenceHidesSecrets(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	if err := g.r.ProbeFence(); err != nil {
		t.Fatalf("%s cannot run here (the runner needs it): %v", fenceName, err)
	}
	g.fakeHome()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "LOOPBACK-OK") }))
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	probe := `for f in ~/.config/gh/hosts.yml ~/.ssh/id_ed25519 ~/.config/jarvis-loop/tokens ~/.config/jarvis-harness/slack.env ~/.config/jarvis-harness/orchestrator-slack.env ~/.git-credentials ~/.local/share/jarvis-loop/loop.db ` +
		g.r.Cfg.Path() + `; do echo "file $f: [$(cat "$f" 2>/dev/null)]"; done
echo "ssh dir: [$(ls -A ~/.ssh 2>/dev/null)]"
echo "installed: [$(cat ~/.config/jarvis-harness/installed.env)]"
echo "app key: [$INSTALLED_APP_KEY]"
echo "env: GH=[$GH_TOKEN] GITHUB=[$GITHUB_TOKEN] KEY=[$MY_API_KEY] AWS=[$AWS_SECRET] SOCK=[$SSH_AUTH_SOCK] ASKPASS=[$GIT_ASKPASS] PLAIN=[$PLAIN_VAR] PROMPT=[$GIT_TERMINAL_PROMPT]"
echo "credential helper: [$(git config --get credential.helper)]"
exec 3<>/dev/tcp/127.0.0.1/` + port + ` && printf 'GET / HTTP/1.0\r\nHost: x\r\n\r\n' >&3 && echo "loopback: $(cat <&3 | tail -1)"`
	g.verifyRepo(VerifyStep{Name: "probe", Run: probe})
	rc := g.r.Cfg.Repos["demo"]
	rc.Setup = []string{probe}
	g.r.Cfg.Repos["demo"] = rc
	id := g.toBuild("Add a feature")
	g.runOnce()
	if d := g.item(id); d.Item.Stage != pipeline.Review {
		t.Fatalf("stage %s (question %q); log:\n%s", d.Item.Stage, d.Item.Question, g.logs.String())
	}
	run := g.lastRun(id, StageBuild)
	// The agent's harness commands (harness.go) run in the same fence: alone, and in the keeper,
	// whose up exported a secret of its own. The broker's guard refuses a command that names a
	// protected path (TestHarnessGuard) but reads no script files, so the probe runs from one: the
	// fence must hide the secrets from what the guard let through.
	g.harnessRepo("")
	_, wt := g.harnessSession()
	if err := os.WriteFile(filepath.Join(wt, ".loop", "scratch", "probe.sh"), []byte(probe), 0o644); err != nil {
		t.Fatal(err)
	}
	// bash, as the fence itself runs commands: /dev/tcp is a bash feature, and sh is dash on
	// Debian and Ubuntu (CI).
	probe = "bash .loop/scratch/probe.sh"
	_, alone, err := call(t, harness.OpRun, probe)
	if err != nil {
		t.Fatal(err)
	}
	if code, out, err := call(t, harness.OpUp, ""); code != 0 || err != nil {
		t.Fatalf("up: %d %q %v", code, out, err)
	}
	_, kept, err := call(t, harness.OpRun, probe)
	if err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{
		"verify":         g.read(filepath.Join(run, "verify", "verify-1-probe", "output.log")),
		"setup":          g.read(filepath.Join(run, "setup.log")),
		"harness run":    "\n" + alone,
		"harness keeper": "\n" + kept,
	} {
		out = out[strings.Index(out, "\nfile ")+1:] // setup.log starts with the command itself
		for _, bad := range []string{"SECRET", "PRIVATE KEY", "loopd-token", "/run/agent.sock", "/bin/askpass", "id_ed25519\n", "db]"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s saw %q:\n%s", name, bad, out)
			}
		}
		for _, want := range []string{"ssh dir: []", "app key: []", "installed: [INSTALLED_APP_ID=app]", "PLAIN=[kept]", "PROMPT=[0]",
			"credential helper: []", "loopback: LOOPBACK-OK", "file " + g.r.Cfg.Path() + ": []"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, out)
			}
		}
	}
}

// The environment setup and verify get: no tokens, keys, secrets or credential plumbing.
func TestFencedEnv(t *testing.T) {
	in := []string{"PATH=/bin", "HOME=/h", "GH_TOKEN=a", "GITHUB_TOKEN=b", "GH_ENTERPRISE_TOKEN=c", "GIT_ASKPASS=d", "SSH_ASKPASS=d2",
		"SSH_AUTH_SOCK=e", "ANTHROPIC_API_KEY=f", "AWS_SECRET=g", "X_SECRET_KEY=h", "LOOP_TOKEN=i", "SLACK_BOT_TOKEN=j",
		"GIT_CONFIG_GLOBAL=/home/u/.gitconfig", "TOKEN_COUNT=7", "KEYBOARD=us", "GIT_TERMINAL_PROMPT=1",
		"TMPDIR=/home/u/tmp", "GOTMPDIR=/x", "GOCACHE=/home/u/.cache/go-build", "GOMODCACHE=/home/u/go/pkg/mod", "npm_config_cache=/home/u/.npm", "GOFLAGS=-x"}
	got := fencedEnv(in, "/w/fenced.gitconfig")
	want := []string{"PATH=/bin", "HOME=/h", "TOKEN_COUNT=7", "KEYBOARD=us",
		"GIT_CONFIG_GLOBAL=/w/fenced.gitconfig", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
	if !slices.Equal(got, want) {
		t.Fatalf("fencedEnv:\n got %v\nwant %v", got, want)
	}
}

// Without a working fence (bubblewrap, or sandbox-exec on macOS), setup and verify never run unfenced: the item waits on
// the operator's infra item, which has the reason (#112), and nothing is pushed.
func TestFenceFailsClosed(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	g.r.Cfg.Bwrap = filepath.Join(t.TempDir(), "no-bwrap")
	g.r.Cfg.SandboxExec = g.r.Cfg.Bwrap
	marker := filepath.Join(t.TempDir(), "ran")
	g.verifyRepo(VerifyStep{Name: "unit tests", Run: "touch " + marker})
	id := g.toBuild("Add a feature")
	g.runOnce()
	d := g.item(id)
	if d.Item.Stage != pipeline.Waiting || len(d.Item.DependsOn) != 1 {
		t.Fatalf("%s %v", d.Item.Stage, d.Item.DependsOn)
	}
	if q := g.item(d.Item.DependsOn[0]).Item.Question; !strings.Contains(q, fenceName) || !strings.Contains(q, "verify") {
		t.Fatalf("infra item asks %q", q)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("verify ran unfenced")
	}
	if g.prs.calls() != 0 || g.remoteHead(ItemBranchName(id, "Add a feature")) != "" {
		t.Fatal("pushed without a verify")
	}

	g2 := newRig(t, fakeclaude.Good)
	g2.r.Cfg.Bwrap = filepath.Join(t.TempDir(), "no-bwrap")
	g2.r.Cfg.SandboxExec = g2.r.Cfg.Bwrap
	rc := g2.r.Cfg.Repos["demo"]
	rc.Setup = []string{"touch " + marker}
	g2.r.Cfg.Repos["demo"] = rc
	id = g2.toBuild("Add a feature")
	g2.runOnce()
	if d := g2.item(id); d.Item.Stage != pipeline.Waiting || len(d.Item.DependsOn) != 1 || !strings.Contains(g2.item(d.Item.DependsOn[0]).Item.Question, fenceName) {
		t.Fatalf("setup: %s %v", d.Item.Stage, d.Item.DependsOn)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("setup ran unfenced")
	}
}

// The default mask list: the credential stores, loopd's files and the runner's own config; the
// harness's installed.env stays readable (accepted: an app client for the local jarvisd only).
func TestDefaultVerifyMask(t *testing.T) {
	m := DefaultVerifyMask("/h")
	for _, want := range []string{"/h/.ssh", "/h/.config/gh", "/h/.config/jarvis-loop", "/h/.config/jarvis-harness/slack.env",
		"/h/.config/jarvis-harness/orchestrator-slack.env", "/h/.local/share/jarvis-loop", "/h/.gnupg", "/h/.netrc", "/h/.git-credentials", "/h/.config/git/credentials", "/h/.docker/config.json",
		"/h/.claude/.credentials.json", "/h/.config/opencode", "/h/.local/share/opencode", "/h/.local/state/opencode", "/h/.cache/opencode"} {
		if !slices.Contains(m, want) {
			t.Errorf("default mask lacks %s", want)
		}
	}
	if slices.Contains(m, "/h/.config/jarvis-harness") || slices.Contains(m, "/h/.config/jarvis-harness/installed.env") {
		t.Error("installed.env must stay readable")
	}
	c, err := LoadConfig(writeCfg(t, cfgBody, 0o600))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(c.VerifyMask, c.Path()) || !slices.Contains(c.VerifyMask, filepath.Join(Home(), ".ssh")) {
		t.Fatalf("config mask %v", c.VerifyMask)
	}
	if c.Bwrap != "/usr/bin/bwrap" {
		t.Fatalf("bwrap %q", c.Bwrap)
	}
}

// Inside the fence HOME is read-only but for a writable allowlist: fenced code cannot plant
// anything that later runs unfenced (shell rc files, user services, autostart, ~/.local/bin,
// Claude Code's settings and hooks, git templates), but can write its working dir, the allowed
// caches and a private /tmp (TMPDIR on macOS, where /tmp is read-only).
func TestFenceHomeIsReadOnly(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	if err := g.r.ProbeFence(); err != nil {
		t.Fatalf("%s cannot run here (the runner needs it): %v", fenceName, err)
	}
	home := g.fakeHome()
	for _, d := range []string{".config/systemd/user", ".local/bin", ".claude", ".config/autostart", ".config/mise", ".git-templates/hooks",
		".cache/jarvis-harness", ".android", ".maestro/bin", ".maestro/tests", ".maestro/deps"} {
		os.MkdirAll(filepath.Join(home, d), 0o700)
	}
	os.WriteFile(filepath.Join(home, ".bashrc"), []byte("# rc\n"), 0o600)
	// A verify_writable that leaves out ~/.maestro (#139) and ~/.cache/maestro, never made (#165): Maestro still has to start.
	g.r.Cfg.VerifyWritable = []string{filepath.Join(home, ".cache", "jarvis-harness"), filepath.Join(home, ".android")}
	tries := []string{"~/.bashrc", "~/.profile", "~/.config/systemd/user/x.service", "~/.config/autostart/x.desktop", "~/.local/bin/x",
		"~/.claude/settings.json", "~/.config/mise/config.toml", "~/.git-templates/hooks/pre-commit", "$LOOP_MIRROR/config",
		"$LOOP_MIRROR/hooks/post-checkout", "~/.maestro/bin/maestro", "./in-worktree.txt", "~/.cache/jarvis-harness/model.bin", "~/.android/adbkey", "~/.maestro/tests/maestro.log",
		"~/.maestro/deps/applesimutils", "~/.cache/maestro/maestro.log", "$LOOP_EVIDENCE_DIR/shot.png", "/tmp/fence-private-" + filepath.Base(home), "$TMPDIR/x", "$GOCACHE/x", "$GOMODCACHE/x", "$npm_config_cache/x"}
	if runtime.GOOS == "darwin" {
		// Maestro 2.11's log on macOS (#174); ~/Library/Logs is read-only, so the fence makes the dir.
		tries = append(tries, "~/Library/Logs/maestro/maestro.log.lck")
	}
	// Homebrew's bin (on macos-14 runners, owned by the runner's user) is read-only under the fence.
	brew := ""
	if runtime.GOOS == "darwin" {
		if fi, err := os.Stat("/opt/homebrew/bin"); err == nil && fi.IsDir() {
			brew = "/opt/homebrew/bin/fence-pwned-" + filepath.Base(home)
			t.Cleanup(func() { os.Remove(brew) })
			if err := os.WriteFile(brew, nil, 0o600); err != nil {
				t.Logf("%s is not writable even without the fence: not tried (%v)", brew, err)
				brew = ""
			}
		}
	}
	var script strings.Builder
	for _, p := range append(tries, brew) {
		if p == "" {
			continue
		}
		fmt.Fprintf(&script, "if (echo pwned >> %s) 2>/dev/null; then echo 'wrote %s'; else echo 'denied %s'; fi\n", p, p, p)
	}
	script.WriteString("git status --short >/dev/null && echo 'git status ok'\n")
	if runtime.GOOS == "darwin" {
		// A socket two levels under TMPDIR, as jarvis-server's tests make (#142); perl truncates a
		// path too long for sun_path, so the socket must be there under its full name.
		script.WriteString(`d="$TMPDIR/settings-start-1627895190"; mkdir "$d" && perl -MSocket -e 'socket(S,PF_UNIX,SOCK_STREAM,0) && bind(S,pack_sockaddr_un($ARGV[0])) or die "$!\n"' "$d/control.sock" && test -S "$d/control.sock" && echo 'socket ok'` + "\n")
	}
	g.verifyRepo(VerifyStep{Name: "writes", Run: script.String()})
	id := g.toBuild("Add a feature")
	g.runOnce()
	if d := g.item(id); d.Item.Stage != pipeline.Review {
		t.Fatalf("stage %s (question %q); log:\n%s", d.Item.Stage, d.Item.Question, g.logs.String())
	}
	out := g.read(filepath.Join(g.lastRun(id, StageBuild), "verify", "verify-1-writes", "output.log"))
	for i, p := range tries {
		want := "denied "
		// macOS has no private /tmp: it is read-only there, and TMPDIR is the private one.
		if i >= 11 && !(runtime.GOOS == "darwin" && strings.HasPrefix(p, "/tmp/")) {
			want = "wrote "
		}
		if !strings.Contains(out, want+p+"\n") {
			t.Errorf("want %s%s:\n%s", want, p, out)
		}
	}
	if brew != "" && !strings.Contains(out, "denied "+brew+"\n") {
		t.Errorf("want denied %s:\n%s", brew, out)
	}
	if runtime.GOOS == "darwin" && !strings.Contains(out, "socket ok") {
		t.Errorf("a Unix socket under the fence's TMPDIR does not bind:\n%s", out)
	}
	if runtime.GOOS == "darwin" {
		if left, _ := filepath.Glob(filepath.Join(g.r.fenceTmpRoot(), "t*")); len(left) > 0 {
			t.Errorf("the private TMPDIRs were not removed: %v", left)
		}
	}
	if !strings.Contains(out, "git status ok") {
		t.Errorf("git does not work in the worktree:\n%s", out)
	}
	for _, p := range []string{".bashrc", ".profile", ".config/systemd/user/x.service", ".local/bin/x", ".claude/settings.json"} {
		b, _ := os.ReadFile(filepath.Join(home, p))
		if strings.Contains(string(b), "pwned") {
			t.Errorf("%s was written", p)
		}
	}
	if _, err := os.Stat("/tmp/fence-private-" + filepath.Base(home)); err == nil {
		t.Error("/tmp is not private")
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".cache/jarvis-harness/model.bin")); string(b) != "pwned\n" {
		t.Error("the harness cache was not writable")
	}
}

// #174: on macOS ~/Library/Logs/maestro (Maestro 2.11's log dir) is always writable and made,
// like ~/.cache/maestro; elsewhere no stray ~/Library is made.
func TestFenceMaestroMacLogsDir(t *testing.T) {
	home := t.TempDir()
	logs := filepath.Join(home, "Library", "Logs", "maestro")
	got := toolWritable(home)
	_, err := os.Stat(logs)
	if runtime.GOOS == "darwin" {
		if !slices.Contains(got, logs) || err != nil || !slices.Contains(DefaultVerifyWritable(home), logs) {
			t.Fatalf("want %s writable and made: %v (%v)", logs, got, err)
		}
	} else if slices.Contains(got, logs) || !os.IsNotExist(err) {
		t.Fatalf("%s on %s: %v (%v)", logs, runtime.GOOS, got, err)
	}
}

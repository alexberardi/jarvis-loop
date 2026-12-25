package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/fakeclaude"
	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// brokenGo makes the rig's Go probe say what the mbp's did (#591); the returned pointer counts
// the probes, and setting the string it closes over mends it.
func (g *rig) brokenGo() (problem *string, probes *int) {
	p, n := `go: no such tool "vet"`, 0
	g.r.GoProbe = func(context.Context) string { n++; return p }
	return &p, &n
}

// A runner whose Go is broken runs no command check that runs go: not run, not reported, so the
// check stays pending for a runner whose Go works, with no "could not run" evidence. Its other
// checks run as before. The probe runs once an hour, and a mended Go runs the go check.
func TestGoBrokenRunnerLeavesGoProofs(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	problem, probes := g.brokenGo()
	id := g.toQAWithProof(t, `[{"kind":"command","run":"go version"},{"kind":"command","run":"grep -q demo README.md"}]`)
	if err := g.r.CheckProofs(g.ctx); err != nil {
		t.Fatal(err)
	}
	d := g.item(id)
	if c := d.Item.Proof.Checks[0]; c.State != pipeline.CheckPending || c.Evidence != "" || c.Fails != 0 {
		t.Fatalf("go check %+v; log:\n%s", c, g.logs.String())
	}
	if c := d.Item.Proof.Checks[1]; c.State != pipeline.CheckPassed {
		t.Fatalf("other check %+v; log:\n%s", c, g.logs.String())
	}
	if n := strings.Count(g.logs.String(), "proof command ended"); n != 1 {
		t.Fatalf("%d commands ran, want only the non-go one; log:\n%s", n, g.logs.String())
	}
	if !strings.Contains(g.logs.String(), `level=WARN msg="go toolchain broken`) {
		t.Fatalf("no warning; log:\n%s", g.logs.String())
	}
	g.loopdClk.Advance(pipeline.ProofRecheck)
	if err := g.r.CheckProofs(g.ctx); err != nil {
		t.Fatal(err)
	}
	if *probes != 1 || g.item(id).Item.Proof.Checks[0].State != pipeline.CheckPending {
		t.Fatalf("probes %d, check %+v", *probes, g.item(id).Item.Proof.Checks[0])
	}
	*problem = ""
	g.clk.Advance(GoToolchainEvery)
	g.loopdClk.Advance(pipeline.ProofRecheck)
	if err := g.r.CheckProofs(g.ctx); err != nil {
		t.Fatal(err)
	}
	if d := g.item(id); *probes != 2 || d.Item.Stage != pipeline.Done || d.Item.Proof.Checks[0].State != pipeline.CheckPassed {
		t.Fatalf("probes %d, stage %s, check %+v; log:\n%s", *probes, d.Item.Stage, d.Item.Proof.Checks[0], g.logs.String())
	}
}

// A runner whose Go is broken names no Go repo in a claim outside land: one whose base has a
// go.mod in the runner's mirror, or whose prepare, setup or verify commands run go. With none
// left it claims only plan and orchestrate turns. A working Go changes nothing.
func TestGoBrokenRunnerClaimsNoGoRepoWork(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	cfg := g.r.Cfg
	all := cfg.RepoNames()
	problem, _ := g.brokenGo()
	*problem = ""
	if repos, stages := g.r.claimRepos(g.ctx, cfg, []string{StageBuild}); !slices.Equal(repos, all) || !slices.Equal(stages, []string{StageBuild}) {
		t.Fatalf("working go: %v %v", repos, stages)
	}

	g = newRig(t, fakeclaude.Good)
	cfg = g.r.Cfg
	g.brokenGo()
	if repos, _ := g.r.claimRepos(g.ctx, cfg, []string{StageBuild}); !slices.Equal(repos, all) {
		t.Fatalf("no Go repo: %v, want %v", repos, all)
	}
	g.pushMain("go.mod", "module demo\n")
	if err := g.r.Git.EnsureMirror(g.ctx, g.r.mirrorPath("demo"), cfg.Repos["demo"]); err != nil {
		t.Fatal(err)
	}
	if repos, _ := g.r.claimRepos(g.ctx, cfg, []string{StageBuild}); slices.Contains(repos, "demo") || slices.Contains(repos, "alex/demo") || !slices.Contains(repos, "alex/other") {
		t.Fatalf("demo has a go.mod: %v", repos)
	}
	if repos, _ := g.r.claimRepos(g.ctx, cfg, []string{StageLand}); !slices.Equal(repos, all) {
		t.Fatalf("land: %v, want %v", repos, all)
	}
	rc := cfg.Repos["other"]
	rc.Verify = []VerifyStep{{Name: "tests", Run: "CGO_ENABLED=1 go test -race ./..."}}
	cfg.Repos["other"] = rc
	repos, stages := g.r.claimRepos(g.ctx, cfg, []string{StageBuild, StagePlan, StageOrchestrate})
	if repos != nil || !slices.Equal(stages, []string{StagePlan, StageOrchestrate}) {
		t.Fatalf("only Go repos: %v %v", repos, stages)
	}
	id := g.toBuild("Go change")
	if g.runOnce() {
		t.Fatalf("claimed a Go repo's build; log:\n%s", g.logs.String())
	}
	if d := g.item(id); d.Item.Stage != pipeline.Build || d.Lease != nil {
		t.Fatalf("stage %s, lease %+v", d.Item.Stage, d.Lease)
	}
}

func TestRunsGo(t *testing.T) {
	for cmd, want := range map[string]bool{
		"go test ./internal/modules/tts/":            true,
		"cd x && go vet ./...":                       true,
		"CGO_ENABLED=1 go test -race ./...":          true,
		"mise exec go@1.27 -- go test -c ./x":        true,
		"(go build ./cmd/x)":                         true,
		"scripts/check":                              false,
		"grep -q golang README.md":                   false,
		"npx jest src/go.test.ts":                    false,
		"python -m pytest tests/test_go_to_sleep.py": false,
	} {
		if got := runsGo(cmd); got != want {
			t.Errorf("runsGo(%q) = %v, want %v", cmd, got, want)
		}
	}
}

// The default probe runs `go tool vet -h` fenced in the agent's environment: go's own "no such
// tool" (or go missing) is a broken toolchain; vet's usage, whatever its exit code, is a working one.
func TestProbeGo(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	if err := g.r.ProbeFence(); err != nil {
		t.Fatalf("bubblewrap cannot run here (the runner needs it): %v", err)
	}
	// Under the work root, which the fence binds in: it puts a private tmpfs over /tmp, where
	// t.TempDir() is on CI.
	bin := filepath.Join(g.r.Config().WorkRoot, "probe-go")
	env := g.r.Env
	for _, c := range []struct{ name, script, want string }{
		{"no vet", "echo 'go: no such tool \"vet\"' >&2; exit 2", `go: no such tool "vet"`},
		{"vet usage", "echo 'usage: vet [flags]'; exit 1", ""},
		{"no go", "", "bash: line 1: go: command not found"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(bin, c.name)
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			sh, err := exec.LookPath("bash") // the fence runs the command with bash
			if err != nil {
				t.Fatal(err)
			}
			os.Symlink(sh, filepath.Join(path, "bash"))
			if c.script != "" {
				os.WriteFile(filepath.Join(path, "go"), []byte("#!/bin/sh\n"+c.script+"\n"), 0o755)
			}
			g.r.Env = append(slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return strings.HasPrefix(kv, "PATH=") }), "PATH="+path)
			got := g.r.probeGo(g.ctx)
			if got != c.want {
				t.Fatalf("probeGo = %q, want %q", got, c.want)
			}
		})
	}
}

func TestVenvPythons(t *testing.T) {
	for _, c := range []struct {
		setup []string
		want  []string
	}{
		{[]string{"/home/u/.local/share/mise/installs/python/3.11.16/bin/python3.11 -m venv .venv && .venv/bin/pip install -e ."},
			[]string{"/home/u/.local/share/mise/installs/python/3.11.16/bin/python3.11"}},
		{[]string{"python3 -m venv .venv"}, []string{"python3"}},
		{[]string{"python3.11 -m  venv .venv", "python3.11 -m venv other"}, []string{"python3.11"}},
		{[]string{"npm ci", "python3 -m pip install x", "uv venv"}, nil},
	} {
		if got := venvPythons(RepoConfig{Setup: c.setup}); !slices.Equal(got, c.want) {
			t.Errorf("venvPythons(%q) = %q, want %q", c.setup, got, c.want)
		}
	}
}

// A runner whose venv python is broken (#6: the devbox's mise python3.11 without venv) names no
// repo whose setup makes a venv with it, outside land; it probes that python once an hour, warns
// once, and names the repo again once the python is mended. Other repos are unaffected.
func TestPythonBrokenRunnerClaimsNoRepoUsingIt(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	cfg := g.r.Cfg
	all := cfg.RepoNames()
	const py = "/x/python3.11"
	rc := cfg.Repos["other"]
	rc.Setup = []string{py + " -m venv .venv && .venv/bin/pip install -e ."}
	cfg.Repos["other"] = rc
	problem, probes := "ModuleNotFoundError: No module named 'venv'", 0
	g.r.PythonProbe = func(_ context.Context, got string) string {
		if got != py {
			t.Errorf("probed %q, want %q", got, py)
		}
		probes++
		return problem
	}
	for range 2 {
		if repos, stages := g.r.claimRepos(g.ctx, cfg, []string{StageBuild}); slices.Contains(repos, "alex/other") || !slices.Contains(repos, "alex/demo") || !slices.Equal(stages, []string{StageBuild}) {
			t.Fatalf("broken python: %v %v", repos, stages)
		}
	}
	if repos, _ := g.r.claimRepos(g.ctx, cfg, []string{StageLand}); !slices.Equal(repos, all) {
		t.Fatalf("land: %v, want %v", repos, all)
	}
	if n := strings.Count(g.logs.String(), `level=WARN msg="python toolchain broken (/x/python3.11)`); probes != 1 || n != 1 {
		t.Fatalf("probes %d, warnings %d; log:\n%s", probes, n, g.logs.String())
	}
	problem = ""
	g.clk.Advance(GoToolchainEvery)
	if repos, _ := g.r.claimRepos(g.ctx, cfg, []string{StageBuild}); !slices.Equal(repos, all) || probes != 2 {
		t.Fatalf("mended: %v, probes %d", repos, probes)
	}
	if !strings.Contains(g.logs.String(), `msg="python toolchain works again (/x/python3.11)"`) {
		t.Fatalf("no mended log:\n%s", g.logs.String())
	}
}

// The default python probe imports venv and ensurepip as setup would run the interpreter: a
// python missing either is broken, one with both works.
func TestProbePython(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	if err := g.r.ProbeFence(); err != nil {
		t.Fatalf("bubblewrap cannot run here (the runner needs it): %v", err)
	}
	dir := filepath.Join(g.r.Config().WorkRoot, "probe-python")
	os.MkdirAll(dir, 0o755)
	for _, c := range []struct{ name, script, want string }{
		{"no venv", "echo \"ModuleNotFoundError: No module named 'venv'\" >&2; exit 1", "ModuleNotFoundError: No module named 'venv'"},
		{"works", "[ \"$2\" = 'import venv, ensurepip' ] || exit 3", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			py := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-"))
			os.WriteFile(py, []byte("#!/bin/sh\n"+c.script+"\n"), 0o755)
			if got := g.r.probePython(g.ctx, py); got != c.want {
				t.Fatalf("probePython = %q, want %q", got, c.want)
			}
		})
	}
}

func TestMiseNodes(t *testing.T) {
	for _, c := range []struct {
		setup []string
		want  []string
	}{
		{[]string{"mise exec node@24 -- npm ci --ignore-scripts"}, []string{"node@24"}},
		{[]string{"cd web && mise exec node@22.1.0 -- npx playwright install", "mise exec node@24 -- npm ci", "mise exec node@22.1.0 -- npm ci"},
			[]string{"node@22.1.0", "node@24"}},
		{[]string{"npm ci", "mise exec node@24 -- node build.js", "mise exec go@1.27 -- go vet ./..."}, nil},
	} {
		if got := miseNodes(RepoConfig{Setup: c.setup}); !slices.Equal(got, c.want) {
			t.Errorf("miseNodes(%q) = %q, want %q", c.setup, got, c.want)
		}
	}
}

// A runner whose mise node has no npm (#90: the devbox's node 24.21.0) names no repo whose setup
// runs npm under it, outside land, warns once with the hand fix, and names it again once mended.
// With every repo dropped it takes only plan and orchestrate turns.
func TestNodeBrokenRunnerClaimsNoRepoUsingIt(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	cfg := g.r.Cfg
	all := cfg.RepoNames()
	rc := cfg.Repos["other"]
	rc.Setup = []string{"mise exec node@24 -- npm ci --ignore-scripts"}
	cfg.Repos["other"] = rc
	problem, probes := "Error: Cannot find module '/x/node/24.21.0/lib/node_modules/npm/bin/npm-cli.js'", 0
	g.r.NodeProbe = func(_ context.Context, got string) string {
		if got != "node@24" {
			t.Errorf("probed %q, want node@24", got)
		}
		probes++
		return problem
	}
	for range 2 {
		if repos, stages := g.r.claimRepos(g.ctx, cfg, []string{StageBuild}); slices.Contains(repos, "alex/other") || !slices.Contains(repos, "alex/demo") || !slices.Equal(stages, []string{StageBuild}) {
			t.Fatalf("broken node: %v %v", repos, stages)
		}
	}
	if repos, _ := g.r.claimRepos(g.ctx, cfg, []string{StageLand}); !slices.Equal(repos, all) {
		t.Fatalf("land: %v, want %v", repos, all)
	}
	if n := strings.Count(g.logs.String(), `level=WARN msg="node toolchain broken (node@24): its repos' work is left to other runners; reinstall it (mise uninstall node@24 && mise install node@24)"`); probes != 1 || n != 1 {
		t.Fatalf("probes %d, warnings %d; log:\n%s", probes, n, g.logs.String())
	}
	for n, rc := range cfg.Repos {
		rc.Setup = []string{"mise exec node@24 -- npm ci"}
		cfg.Repos[n] = rc
	}
	if repos, stages := g.r.claimRepos(g.ctx, cfg, []string{StageBuild, StagePlan, StageOrchestrate}); repos != nil || !slices.Equal(stages, []string{StagePlan, StageOrchestrate}) {
		t.Fatalf("all broken: %v %v", repos, stages)
	}
	problem = ""
	g.clk.Advance(GoToolchainEvery)
	if repos, _ := g.r.claimRepos(g.ctx, cfg, []string{StageBuild}); !slices.Equal(repos, all) {
		t.Fatalf("mended: %v", repos)
	}
	if !strings.Contains(g.logs.String(), `msg="node toolchain works again (node@24)"`) {
		t.Fatalf("no mended log:\n%s", g.logs.String())
	}
}

// The default node probe runs npm under mise as setup would: a node whose npm is missing reports
// the npm error line (not node's trailing version line), one whose npm runs works.
func TestProbeNode(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	if err := g.r.ProbeFence(); err != nil {
		t.Fatalf("bubblewrap cannot run here (the runner needs it): %v", err)
	}
	dir := filepath.Join(g.r.Config().WorkRoot, "probe-node")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "mise"), []byte(`#!/bin/sh
[ "$*" = 'exec node@22 -- npm --version' ] && { echo 10.9.8; exit 0; }
printf "node:internal/modules/cjs/loader:1386\n  throw err;\nError: Cannot find module '/x/npm-cli.js'\n  code: 'MODULE_NOT_FOUND',\n}\n\nNode.js v24.21.0\n" >&2
exit 1
`), 0o755)
	g.r.Env = prependPath(g.r.Env, dir) // the fence runs with r.Env, not the test's own environment
	for spec, want := range map[string]string{"node@24": "Error: Cannot find module '/x/npm-cli.js'", "node@22": ""} {
		if got := g.r.probeNode(g.ctx, spec); got != want {
			t.Errorf("probeNode(%s) = %q, want %q", spec, got, want)
		}
	}
}

// A runner offering the emulator whose Android toolchain is broken (the mbp: no NDK, #175)
// claims without the emulator, once a probe an hour, and offers it again once mended. With
// only_resources ["emulator"] it claims nothing; a runner without the emulator never probes.
func TestAndroidBrokenRunnerClaimsNoEmulatorWork(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	problem, probes := "no ndk in /Users/x/Library/Android/sdk", 0
	g.r.AndroidProbe = func(context.Context) string { probes++; return problem }
	cfg := *g.r.Cfg
	cfg.Capabilities = []string{"gpu"}
	if got := g.r.claimConfig(g.ctx, &cfg); got != &cfg || probes != 0 {
		t.Fatalf("no emulator: probes %d, cfg changed %v", probes, got != &cfg)
	}
	cfg.Capabilities = []string{"emulator", "macos"}
	cfg.OnlyResources = []string{"emulator", "macos"}
	for range 2 {
		got := g.r.claimConfig(g.ctx, &cfg)
		if got == nil || !slices.Equal(got.Capabilities, []string{"macos"}) || !slices.Equal(got.OnlyResources, []string{"macos"}) {
			t.Fatalf("broken: %+v", got)
		}
	}
	if !slices.Equal(cfg.Capabilities, []string{"emulator", "macos"}) {
		t.Fatalf("config changed: %v", cfg.Capabilities)
	}
	if n := strings.Count(g.logs.String(), `level=WARN msg="android toolchain broken: emulator work is left to other runners"`); probes != 1 || n != 1 {
		t.Fatalf("probes %d, warnings %d; log:\n%s", probes, n, g.logs.String())
	}
	cfg.OnlyResources = []string{"emulator"}
	if got := g.r.claimConfig(g.ctx, &cfg); got != nil {
		t.Fatalf("only emulator: %+v, want no claim", got)
	}
	problem = ""
	g.clk.Advance(GoToolchainEvery)
	if got := g.r.claimConfig(g.ctx, &cfg); got != &cfg {
		t.Fatalf("mended: %+v", got)
	}
	if !strings.Contains(g.logs.String(), `msg="android toolchain works again"`) {
		t.Fatalf("no mended log:\n%s", g.logs.String())
	}
}

func TestAndroidSDK(t *testing.T) {
	for _, c := range []struct {
		env        []string
		goos, want string
	}{
		{[]string{"HOME=/h", "ANDROID_SDK_ROOT=/r", "ANDROID_HOME=/a"}, "linux", "/a"},
		{[]string{"HOME=/h", "ANDROID_SDK_ROOT=/r"}, "darwin", "/r"},
		{[]string{"HOME=/h"}, "darwin", "/h/Library/Android/sdk"},
		{[]string{"HOME=/h", "ANDROID_HOME="}, "linux", "/h/Android/Sdk"},
	} {
		if got := androidSDK(c.env, c.goos); got != c.want {
			t.Errorf("androidSDK(%v, %s) = %q, want %q", c.env, c.goos, got, c.want)
		}
	}
}

// The default Android probe: an SDK without an NDK or build-tools is broken, one with both runs
// java fenced as the harness would, and a failing java is the problem.
func TestProbeAndroid(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	if err := g.r.ProbeFence(); err != nil {
		t.Fatalf("bubblewrap cannot run here (the runner needs it): %v", err)
	}
	sdk, bin := t.TempDir(), filepath.Join(g.r.Config().WorkRoot, "probe-java")
	os.MkdirAll(bin, 0o755)
	java := filepath.Join(bin, "java")
	g.r.Env = prependPath(append(slices.Clone(g.r.Env), "ANDROID_HOME="+sdk), bin)
	if got := g.r.probeAndroid(g.ctx); !strings.HasPrefix(got, "no ndk in "+sdk) {
		t.Fatalf("empty SDK: %q", got)
	}
	os.MkdirAll(filepath.Join(sdk, "ndk", "27.1.12297006"), 0o755)
	if got := g.r.probeAndroid(g.ctx); !strings.HasPrefix(got, "no build-tools in "+sdk) {
		t.Fatalf("no build-tools: %q", got)
	}
	os.MkdirAll(filepath.Join(sdk, "build-tools", "35.0.0"), 0o755)
	os.WriteFile(java, []byte("#!/bin/sh\necho 'mise ERROR No version is set for shim: java' >&2\nexit 1\n"), 0o755)
	if got := g.r.probeAndroid(g.ctx); got != "mise ERROR No version is set for shim: java" {
		t.Fatalf("broken java: %q", got)
	}
	os.WriteFile(java, []byte("#!/bin/sh\necho 'openjdk version \"17.0.12\"' >&2\n"), 0o755)
	if got := g.r.probeAndroid(g.ctx); got != "" {
		t.Fatalf("working: %q", got)
	}
}

package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// The runner's Go toolchain check (#591, docs/decisions/2026-10-23-proof-env-hardening.md): a
// runner whose Go cannot run `go test` (the mbp's mise go@1.27 without $GOTOOLDIR/vet) runs no
// command check that runs go, and claims no work in a Go repo, so a healthy runner gets both.
// envFailure already keeps such a failure from striking; this keeps the broken runner from
// overwriting the check's evidence with "could not run" each pass and from erroring Go verifies.

// GoToolchainEvery is how often the runner checks its Go again.
const GoToolchainEvery = time.Hour

// GoProbeTimeout bounds one check.
const GoProbeTimeout = time.Minute

// goHealth is the last check of the runner's Go.
type goHealth struct {
	mu      sync.Mutex
	checked time.Time
	done    bool
	problem string
}

// goBroken returns why the runner's Go cannot run go test ("" when it can), checking it at most
// every GoToolchainEvery (GoProbe, default probeGo).
func (r *Runner) goBroken(ctx context.Context) string {
	probe := r.GoProbe
	if probe == nil {
		probe = r.probeGo
	}
	return r.recheck(ctx, &r.goh, probe,
		"go toolchain broken: go proofs and Go repos' work are left to other runners", "go toolchain works again")
}

// recheck returns h's problem ("" when none), running probe at most every GoToolchainEvery and
// logging broken (WARN) only when the problem changes and mended (INFO) when it clears.
func (r *Runner) recheck(ctx context.Context, h *goHealth, probe func(context.Context) string, broken, mended string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := r.Clock.Now()
	if h.done && now.Sub(h.checked) < GoToolchainEvery {
		return h.problem
	}
	p := probe(ctx)
	if ctx.Err() != nil {
		return h.problem
	}
	switch {
	case p != "" && p != h.problem:
		r.Log.Warn(broken, "problem", p)
	case p == "" && h.problem != "":
		r.Log.Info(mended)
	}
	h.checked, h.done, h.problem = now, true, p
	return p
}

// probeGo runs `go tool vet -h` (go test runs vet) as proofs run commands, fenced in the agent's
// environment: a toolchain failure (envFailure: go missing, no such tool, no GOROOT, mise) is the
// problem. Anything else, the fence missing included, counts as working: the command checks have
// their own handling of that.
func (r *Runner) probeGo(ctx context.Context) string {
	dir := r.Config().WorkRoot
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	out, err := r.shell(ctx, dir, "go tool vet -h", GoProbeTimeout)
	var ee *exec.ExitError
	if errors.As(err, &ee) && envFailure(ee.ExitCode(), out, GoProbeTimeout) {
		return clip(lastLine(tail(out, 5)), 300)
	}
	return ""
}

// goCommand matches a shell line that runs go (`go test`, `mise exec go@1.27 -- go vet`).
var goCommand = regexp.MustCompile("(^|[\\s;&|(`])go\\s+\\w")

// runsGo tells whether a command runs go.
func runsGo(command string) bool { return goCommand.MatchString(command) }

// goRepo tells whether a repo is a Go repo: its base has a go.mod in the runner's mirror, or its
// prepare, setup or verify commands run go.
func (r *Runner) goRepo(ctx context.Context, key string, repo RepoConfig) bool {
	if mirror := r.mirrorPath(key); dirExists(mirror) {
		if _, err := r.Git.run(ctx, mirror, "cat-file", "-e", "refs/remotes/origin/"+repo.Base+":go.mod"); err == nil {
			return true
		}
	}
	cmds := slices.Concat(repo.Prepare, repo.Setup)
	for _, v := range repo.Verify {
		cmds = append(cmds, v.Run)
	}
	return slices.ContainsFunc(cmds, runsGo)
}

// claimRepos is what a claim in stages asks for: the repos to name (cfg.RepoNames()) and the
// stages left. While the runner's Go is broken, a claim outside land names no Go repo, and while
// a repo's venv python is broken (pythonBroken) none of that repo; with none left, it takes only
// plan and orchestrate turns (no stages: claim nothing). The same holds for a repo whose setup
// runs npm under a mise node that has no working npm (nodeBroken). Go is probed only when the
// runner has a Go repo, a python only when a repo's setup makes a venv with it, a node only when
// a repo's setup runs npm under it.
func (r *Runner) claimRepos(ctx context.Context, cfg *Config, stages []string) ([]string, []string) {
	names := cfg.RepoNames()
	if len(names) == 0 || slices.Equal(stages, []string{StageLand}) {
		return names, stages
	}
	goBroken := sync.OnceValue(func() bool { return r.goBroken(ctx) != "" })
	kept := slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		key, repo, _ := cfg.Repo(n)
		if slices.ContainsFunc(venvPythons(repo), func(py string) bool { return r.pythonBroken(ctx, py) != "" }) {
			return true
		}
		if slices.ContainsFunc(miseNodes(repo), func(n string) bool { return r.nodeBroken(ctx, n) != "" }) {
			return true
		}
		return r.goRepo(ctx, key, repo) && goBroken()
	})
	if len(kept) == len(names) {
		return names, stages
	}
	if len(kept) > 0 {
		return kept, stages
	}
	turns := slices.DeleteFunc(slices.Clone(stages), func(s string) bool {
		return s != StagePlan && s != StageOrchestrate
	})
	return nil, turns
}

// The runner's Python check (#6): a repo whose setup makes a venv (`<python> -m venv .venv`)
// fails every run in setup when that python cannot (the devbox's mise python3.11 without its
// venv module). Each such python is probed like Go, and while one is broken the runner claims
// none of the repos that use it, instead of failing their items.

// venvPython matches the interpreter a shell line makes a venv with.
var venvPython = regexp.MustCompile(`(\S*python[\d.]*)\s+-m\s+venv\b`)

// venvPythons are the interpreters a repo's prepare and setup commands make a venv with.
func venvPythons(repo RepoConfig) []string { return setupMatches(repo, venvPython) }

// setupMatches are the unique first groups re matches in a repo's prepare and setup commands.
func setupMatches(repo RepoConfig, re *regexp.Regexp) []string {
	var got []string
	for _, c := range slices.Concat(repo.Prepare, repo.Setup) {
		for _, m := range re.FindAllStringSubmatch(c, -1) {
			if !slices.Contains(got, m[1]) {
				got = append(got, m[1])
			}
		}
	}
	return got
}

// toolHealth is the health record of one probed tool (a python path, a mise node spec).
func (r *Runner) toolHealth(key string) *goHealth {
	r.pyMu.Lock()
	defer r.pyMu.Unlock()
	if r.pyh == nil {
		r.pyh = map[string]*goHealth{}
	}
	if r.pyh[key] == nil {
		r.pyh[key] = &goHealth{}
	}
	return r.pyh[key]
}

// pythonBroken returns why py cannot make a venv ("" when it can), checking it at most every
// GoToolchainEvery (PythonProbe, default probePython).
func (r *Runner) pythonBroken(ctx context.Context, py string) string {
	h := r.toolHealth(py)
	probe := r.PythonProbe
	if probe == nil {
		probe = r.probePython
	}
	return r.recheck(ctx, h, func(ctx context.Context) string { return probe(ctx, py) },
		"python toolchain broken ("+py+"): its repos' work is left to other runners", "python toolchain works again ("+py+")")
}

// probePython runs `<py> -c 'import venv, ensurepip'` as setup runs commands: `-m venv` needs
// both (a Debian python without ensurepip fails it too). A non-zero exit is the problem; anything
// else, the fence missing included, counts as working, as for Go.
func (r *Runner) probePython(ctx context.Context, py string) string {
	dir := r.Config().WorkRoot
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	out, err := r.shell(ctx, dir, py+" -c 'import venv, ensurepip'", GoProbeTimeout)
	return exitProblem(py, out, err)
}

// exitProblem is what a probe that exited non-zero says: its last line naming an error, else its
// last line ("" when it exited 0 or did not run: that counts as working).
func exitProblem(what, out string, err error) string {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return ""
	}
	lines := strings.Split(tail(out, 30), "\n")
	if i := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "Error") }); i >= 0 {
		return clip(strings.TrimSpace(lines[i]), 300)
	}
	if p := clip(lastLine(tail(out, 5)), 300); p != "" {
		return p
	}
	return what + ": " + err.Error()
}

// The runner's node check (#90): a repo whose setup runs npm under a mise node
// (`mise exec node@24 -- npm ci`) fails every run in setup when that node install has no npm (the
// devbox's node 24.21.0 with an empty lib/). Each such node is probed like a python. The runner
// does not reinstall it: the mise install dir is shared with the user's shells and other runners.

// miseNode matches the mise node spec a shell line runs npm or npx under.
var miseNode = regexp.MustCompile(`mise\s+exec\s+(node@\S+)\s+--\s+(?:npm|npx)\b`)

// miseNodes are the mise node specs a repo's prepare and setup commands run npm under.
func miseNodes(repo RepoConfig) []string { return setupMatches(repo, miseNode) }

// nodeBroken returns why spec's npm cannot run ("" when it can), checking it at most every
// GoToolchainEvery (NodeProbe, default probeNode).
func (r *Runner) nodeBroken(ctx context.Context, spec string) string {
	probe := r.NodeProbe
	if probe == nil {
		probe = r.probeNode
	}
	return r.recheck(ctx, r.toolHealth(spec), func(ctx context.Context) string { return probe(ctx, spec) },
		"node toolchain broken ("+spec+"): its repos' work is left to other runners; reinstall it (mise uninstall "+spec+" && mise install "+spec+")",
		"node toolchain works again ("+spec+")")
}

// probeNode runs `mise exec <spec> -- npm --version` as setup runs commands. A non-zero exit is
// the problem (the "Cannot find module .../npm-cli.js" line); anything else counts as working.
func (r *Runner) probeNode(ctx context.Context, spec string) string {
	dir := r.Config().WorkRoot
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	out, err := r.shell(ctx, dir, "mise exec "+spec+" -- npm --version", GoProbeTimeout)
	return exitProblem(spec, out, err)
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// The runner's Android check (#175): a runner that offers the emulator takes Android builds,
// reviews and QA, which need the APK built (an SDK with an NDK and build-tools, and java). The
// mbp offered it without them and failed each such run. While the check fails, the runner claims
// without the emulator capability, so that work is left to other runners; the config is unchanged.

// androidBroken returns why the runner cannot build an Android app ("" when it can), checking it
// at most every GoToolchainEvery (AndroidProbe, default probeAndroid).
func (r *Runner) androidBroken(ctx context.Context) string {
	probe := r.AndroidProbe
	if probe == nil {
		probe = r.probeAndroid
	}
	return r.recheck(ctx, &r.androidh, probe,
		"android toolchain broken: emulator work is left to other runners", "android toolchain works again")
}

// claimConfig is cfg as a claim offers it: without the emulator capability (and only_resources
// entry) while androidBroken; nil when only_resources named nothing else (an empty list would
// mean everything). It probes only a runner that offers the emulator.
func (r *Runner) claimConfig(ctx context.Context, cfg *Config) *Config {
	emu := pipeline.ResourceEmulator
	if !slices.Contains(cfg.Capabilities, emu) || r.androidBroken(ctx) == "" {
		return cfg
	}
	c := *cfg
	drop := func(s string) bool { return s == emu }
	c.Capabilities = slices.DeleteFunc(slices.Clone(cfg.Capabilities), drop)
	if len(cfg.OnlyResources) > 0 {
		if c.OnlyResources = slices.DeleteFunc(slices.Clone(cfg.OnlyResources), drop); len(c.OnlyResources) == 0 {
			return nil
		}
	}
	return &c
}

// probeAndroid checks the SDK the harness uses ($ANDROID_HOME, else $ANDROID_SDK_ROOT, else the
// platform default) has an NDK and build-tools, then runs `java -version` as the harness runs
// commands (fenced, the runner's PATH with its mise shims). A non-zero exit is the problem.
func (r *Runner) probeAndroid(ctx context.Context) string {
	sdk := androidSDK(r.agentEnv(), runtime.GOOS)
	for _, sub := range []string{"ndk", "build-tools"} {
		if m, _ := filepath.Glob(filepath.Join(sdk, sub, "*")); len(m) == 0 {
			return "no " + sub + " in " + sdk + ` (sdkmanager "ndk;<ver>" "build-tools;<ver>")`
		}
	}
	dir := r.Config().WorkRoot
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	out, err := r.shell(ctx, dir, "java -version", GoProbeTimeout)
	return exitProblem("java", out, err)
}

// androidSDK is the Android SDK dir a command with env sees.
func androidSDK(env []string, goos string) string {
	for _, k := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if v, _ := envLookup(env, k); v != "" {
			return v
		}
	}
	if goos == "darwin" {
		return filepath.Join(envHome(env), "Library", "Android", "sdk")
	}
	return filepath.Join(envHome(env), "Android", "Sdk")
}

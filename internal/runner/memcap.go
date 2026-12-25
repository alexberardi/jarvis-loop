package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The memory cap (#58, docs/decisions/2026-12-23-run-memory-cap.md): every agent session and
// every fenced command (setup, verify, pytest rounds, proofs, the harness) runs under a memory
// limit, so a run cannot starve the box it shares with the user's desktop. On Linux each command
// is a transient systemd user scope with MemoryMax and no swap (the kernel kills inside it at the
// limit); where `systemd-run --user` does not work (macOS, CI, a box without a user manager) a
// shell watchdog samples the command's process tree and kills it past the limit. Either way a
// wrapper shell writes what happened (oom_kill, peak) to a stats file the runner reads after the
// command, and a command killed by its limit is a harness error, never the change's failure.

// memMarker is the wrapper shell's $0: the stats path and the limit follow it in the argv.
const memMarker = "loop-memcap"

// memScopeScript runs inside the scope: the command, then the scope's own counters. The scope's
// OOMPolicy=continue keeps this shell alive when the kernel kills the command. The wrappers' own
// tools come from /usr/bin and /bin first: a fenced command's PATH may hold only its toolchain.
const memScopeScript = `s=$1; shift 2
"$@"; rc=$?
PATH=/usr/bin:/bin:$PATH
g=/sys/fs/cgroup$(sed -n 's/^0:://p' /proc/self/cgroup)
printf 'oom_kill %s\npeak %s\n' "$(sed -n 's/^oom_kill //p' "$g/memory.events" 2>/dev/null)" "$(cat "$g/memory.peak" 2>/dev/null)" >"$s.t" && mv -f "$s.t" "$s"
exit $rc`

// memWatchScript is the watchdog: every second, the RSS of the command's process tree (by parent
// pid, so bubblewrap's new session is in it); past the limit (KiB) it writes the stats, then
// kills the tree's biggest process, as the kernel's OOM killer does in a scope. shortcut: a
// sampled RSS, not a hard cap (an allocation faster than the sample overshoots); the hard cap is
// the systemd scope. stdin goes to the command through fd 9: a shell gives a background job
// /dev/null before its own redirections (dash), so "<&0" alone would not keep it.
const memWatchScript = `s=$1 l=$2; shift 2
exec 9<&0
"$@" <&9 9<&- &
c=$!
exec 9<&-
(
  PATH=/usr/bin:/bin:$PATH
  peak=0 oom=0
  while sleep 1; do
    set -- $(ps -A -o pid= -o ppid= -o rss= | awk -v root="$c" '
      { pp[$1] = $2; rss[$1] = $3 }
      END { for (p in pp) { q = p; n = 0; while (q != root && q > 1 && n++ < 64) q = pp[q]; if (q == root) { sum += rss[p]; if (rss[p] + 0 > big) { big = rss[p] + 0; bp = p } } } print sum + 0, bp + 0 }')
    over=0
    [ "${1:-0}" -gt "$peak" ] && peak=$1
    [ "${1:-0}" -gt "$l" ] && oom=1 over=1
    printf 'oom_kill %s\npeak %s\n' "$oom" "$((peak * 1024))" >"$s.t" && mv -f "$s.t" "$s"
    [ "$over" = 1 ] && kill -9 "$2" 2>/dev/null
  done
) </dev/null >/dev/null 2>&1 &
w=$!
wait "$c"; rc=$?
kill "$w" 2>/dev/null
exit $rc`

// DefaultMemoryCaps are the caps sized from the machine's RAM (total bytes) for a runner.json that
// names none (docs/decisions/2026-12-24-runner-self-care.md): a reserve of max(4 GiB, 20% of RAM)
// stays for the user and the OS, the harness and verify commands get the rest (at least half the
// RAM), and an agent session 25% of RAM but at least 8 GiB, an Android build an agent runs itself
// (peaks 4.6–7.6 GiB), and never above the harness cap. 16 GiB: 8 and 12 GiB; 30 GiB: 8 and 24 GiB.
func DefaultMemoryCaps(total int64) (agent, harness int64) {
	harness = max(total-max(4<<30, total/5), total/2)
	return min(max(total/4, 8<<30), harness), harness
}

// HarnessMemoryLimit is harness_memory_max's cap: MemoryLimit's, with "" the harness cap of
// DefaultMemoryCaps (16G when the total is unknown).
func HarnessMemoryLimit(spec string, total int64) (int64, error) {
	if strings.TrimSpace(spec) != "" {
		return MemoryLimit(spec, total)
	}
	if total <= 0 {
		return 16 << 30, nil
	}
	_, h := DefaultMemoryCaps(total)
	return h, nil
}

// MemoryLimit is the per-command memory cap in bytes from spec (Config.MemoryMax): "off" none
// (0), "" the agent cap of DefaultMemoryCaps, "N%" of total, or a size ("8G", "512M", "1048576").
func MemoryLimit(spec string, total int64) (int64, error) {
	spec = strings.TrimSpace(spec)
	switch {
	case spec == "off":
		return 0, nil
	case spec == "" && total > 0:
		agent, _ := DefaultMemoryCaps(total)
		return agent, nil
	case spec == "":
		spec = "25%" // refused below: the total is unknown
	}
	if p, ok := strings.CutSuffix(spec, "%"); ok {
		n, err := strconv.ParseFloat(p, 64)
		if err != nil || n <= 0 || n > 100 {
			return 0, fmt.Errorf("memory_max %q: a percentage is above 0 and at most 100", spec)
		}
		if total <= 0 {
			return 0, fmt.Errorf("memory_max %q: the machine's total memory is unknown; give a size such as \"8G\"", spec)
		}
		return int64(float64(total) * n / 100), nil
	}
	mult := int64(1)
	if i := strings.IndexAny(spec, "KMGTkmgt"); i >= 0 && i == len(spec)-1 {
		mult = int64(1) << (10 * (strings.IndexByte("KMGT", spec[i]&^0x20) + 1))
		spec = spec[:i]
	}
	n, err := strconv.ParseInt(spec, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("memory_max %q: want \"off\", a percentage (\"25%%\") or a size (\"8G\", \"512M\")", spec)
	}
	if n*mult < 64<<20 {
		return 0, fmt.Errorf("memory_max %q is under 64M: no agent session fits", spec)
	}
	return n * mult, nil
}

// totalMemory is the machine's RAM in bytes, 0 when unknown.
func totalMemory() int64 {
	if runtime.GOOS == "darwin" {
		out, err := exec.Command("/usr/sbin/sysctl", "-n", "hw.memsize").Output()
		if err != nil {
			return 0
		}
		n, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		return n
	}
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "MemTotal:"); ok {
			kb, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "kB")), 10, 64)
			return kb << 10
		}
	}
	return 0
}

// memScopes says once whether systemd-run --user can make a capped scope here.
func (r *Runner) memScopes() bool {
	r.memOnce.Do(func() {
		if runtime.GOOS != "linux" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "systemd-run", append(memScopeArgs(1<<30), "true")...)
		cmd.Env = r.agentEnv()
		out, err := cmd.CombinedOutput()
		r.memScope = err == nil
		if err != nil && r.Log != nil {
			r.Log.Warn("systemd-run --user does not work here: commands run under the memory watchdog instead", "err", err, "output", clip(strings.TrimSpace(string(out)), 300))
		}
	})
	return r.memScope
}

// MemoryCap is the per-command limit (0: none), the harness and verify commands' limit, and
// whether systemd scopes enforce them (else the watchdog), for the runner's start log.
func (r *Runner) MemoryCap() (limit, harness int64, scopes bool) {
	limit = r.Config().memLimit
	return limit, r.Config().harnessMemLimit, limit > 0 && r.memScopes()
}

func memScopeArgs(limit int64) []string {
	return []string{"--user", "--scope", "--quiet", "--collect", "-p", "MemoryMax=" + strconv.FormatInt(limit, 10),
		"-p", "MemorySwapMax=0", "-p", "OOMPolicy=continue", "--"}
}

// memCap puts cmd (not started) under the runner's memory limit: its argv goes behind the
// wrapper (and on Linux systemd-run). It does nothing with no limit, or when cmd already has one.
func (r *Runner) memCap(cmd *exec.Cmd) error {
	return r.memCapAt(cmd, r.Config().memLimit)
}

// memCapAt is memCap with limit (0: none).
func (r *Runner) memCapAt(cmd *exec.Cmd, limit int64) error {
	if limit <= 0 || slices.Contains(cmd.Args, memMarker) {
		return nil
	}
	// Under fence-tmp, which the fence cannot write and the runner clears at start.
	dir := filepath.Join(r.Config().WorkRoot, "fence-tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	stats := filepath.Join(dir, "mem-"+randHex(8))
	argv := append([]string{"/bin/sh", "-c", memWatchScript, memMarker, stats, strconv.FormatInt(limit>>10, 10), cmd.Path}, cmd.Args[1:]...)
	if r.memScopes() {
		bin, err := exec.LookPath("systemd-run")
		if err != nil {
			return err
		}
		argv[2] = memScopeScript
		pre := append([]string{bin}, memScopeArgs(limit)...)
		// systemd-run finds the user manager through these, which a fenced command's own
		// environment drops: they go to systemd-run, and env takes them out again inside the scope.
		if cmd.Env != nil {
			unset := []string{"/usr/bin/env"}
			for _, k := range []string{"XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
				if _, ok := envLookup(cmd.Env, k); ok {
					continue
				}
				if v, ok := envLookup(r.agentEnv(), k); ok {
					cmd.Env = append(cmd.Env, k+"="+v)
					unset = append(unset, "-u", k)
				}
			}
			if len(unset) > 1 {
				pre = append(pre, unset...)
			}
		}
		argv = append(pre, argv...)
	}
	cmd.Path, cmd.Args = argv[0], argv
	return nil
}

// envLookup is k's value in env (the last one wins, as in exec).
func envLookup(env []string, k string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], k+"="); ok {
			return v, true
		}
	}
	return "", false
}

// memUse is what a capped command used: whether its limit killed something in it, and its peak.
type memUse struct {
	OOM         bool
	Peak, Limit int64
}

// memStats reads (and removes) the stats a capped command left; ok is false for a command with
// no cap or no stats (killed with its wrapper, or never started).
func memStats(cmd *exec.Cmd) (u memUse, ok bool) {
	i := slices.Index(cmd.Args, memMarker)
	if i < 0 || i+2 >= len(cmd.Args) {
		return u, false
	}
	stats := cmd.Args[i+1]
	kb, _ := strconv.ParseInt(cmd.Args[i+2], 10, 64)
	u.Limit = kb << 10
	b, err := os.ReadFile(stats)
	if err != nil {
		return u, false
	}
	os.Remove(stats)
	for _, line := range strings.Split(string(b), "\n") {
		k, v, _ := strings.Cut(line, " ")
		n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		switch k {
		case "oom_kill":
			u.OOM = n > 0
		case "peak":
			u.Peak = n
		}
	}
	return u, true
}

// oomError is a command its memory limit killed: a harness error, not the change's failure.
type oomError struct{ msg string }

func (e *oomError) Error() string { return e.msg }

// err is the harness error for a command (step names it) its limit killed, nil otherwise.
func (u memUse) err(step string) error {
	if !u.OOM {
		return nil
	}
	return &oomError{fmt.Sprintf("out of memory: %s peaked at %s (limit %s); the runner's memory cap killed it", step, mib(u.Peak), mib(u.Limit))}
}

func mib(b int64) string {
	if b >= 1<<30 {
		return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30))
	}
	return fmt.Sprintf("%d MiB", b>>20)
}

// isOOM: err is (or wraps) a memory-limit kill.
func isOOM(err error) bool {
	var oe *oomError
	return errors.As(err, &oe)
}

// cgroupUse reads a live process's cgroup counters (Linux, cgroup v2): for a capped command
// killed with its wrapper, which then leaves no stats.
func cgroupUse(pid int) (u memUse, ok bool) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		return u, false
	}
	var g string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if v, found := strings.CutPrefix(line, "0::"); found {
			g = v
		}
	}
	if !strings.HasSuffix(g, ".scope") {
		return u, false // not in a scope of its own: the counters would be the runner's
	}
	g = filepath.Join("/sys/fs/cgroup", g)
	ev, err := os.ReadFile(filepath.Join(g, "memory.events"))
	if err != nil {
		return u, false
	}
	for _, line := range strings.Split(string(ev), "\n") {
		if v, isOOM := strings.CutPrefix(line, "oom_kill "); isOOM {
			n, _ := strconv.ParseInt(v, 10, 64)
			u.OOM = n > 0
		}
	}
	pk, _ := os.ReadFile(filepath.Join(g, "memory.peak"))
	u.Peak, _ = strconv.ParseInt(strings.TrimSpace(string(pk)), 10, 64)
	mx, _ := os.ReadFile(filepath.Join(g, "memory.max"))
	u.Limit, _ = strconv.ParseInt(strings.TrimSpace(string(mx)), 10, 64)
	return u, true
}

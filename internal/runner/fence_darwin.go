//go:build darwin

package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// fenceName is the fence here, as messages name it.
const fenceName = "sandbox-exec"

func (r *Runner) fenceBinary() string {
	if r.Config().SandboxExec == "" {
		return DefaultSandboxExec
	}
	return r.Config().SandboxExec
}

// brewPrefixes are Homebrew's prefixes (Apple Silicon's, Intel's). The user who installed Homebrew
// owns them and the runner's PATH puts their bin before /usr/bin, so a fenced command that could
// write there could replace gh or git for the runner's next unfenced call: they are read-only.
var brewPrefixes = []string{"/opt/homebrew", "/usr/local"}

// fenceCommand is the command under sandbox-exec: HOME, the work root, /tmp and Homebrew's
// prefixes read-only, the writable paths and a private TMPDIR (under fenceTmpRoot, short enough
// for a Unix socket under it, removed when the command ends, and the rest cleared at the runner's start) writable, the plumbing and read-only paths inside them read-only again, the masks unreadable.
// There is no mount namespace: /tmp cannot be made private, so it is read-only instead, and
// Visible needs nothing (nothing is hidden behind a private /tmp).
func (r *Runner) fenceCommand(f fenceSpec) (*exec.Cmd, error) {
	dir, o := f.dir, f.o
	tmpRoot := r.fenceTmpRoot()
	if err := ownPrivateDir(tmpRoot); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(tmpRoot, "t")
	if err != nil {
		return nil, err
	}
	if err := checkSocketRoom(tmp); err != nil {
		os.Remove(tmp)
		return nil, err
	}
	var s sbplSpec
	for _, p := range []string{f.home, r.Config().WorkRoot, "/tmp", "/private/tmp"} {
		s.ReadOnly = append(s.ReadOnly, realPath(p))
	}
	for _, p := range brewPrefixes {
		if _, err := os.Stat(p); err == nil {
			s.ReadOnly = append(s.ReadOnly, realPath(p))
		}
	}
	admin := gitAdminDir(dir)
	writable := append([]string{dir, f.cacheRoot, tmp}, o.Writable...)
	writable = append(append(append(writable, r.Config().VerifyWritable...), toolWritable(f.home)...), admin)
	for _, p := range writable {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			s.Writable = append(s.Writable, realPath(p))
		}
	}
	for _, p := range append(append(worktreePlumbing(dir, admin), o.ReadOnly...), installReadOnly(f.home)...) {
		if _, err := os.Stat(p); err == nil {
			s.Protected = append(s.Protected, realPath(p))
		}
	}
	for _, p := range r.Config().VerifyMask {
		if _, err := os.Stat(p); err == nil {
			s.Masked = append(s.Masked, realPath(p))
		}
	}
	for _, p := range o.Readable {
		if _, err := os.Stat(p); err == nil {
			s.Readable = append(s.Readable, realPath(p))
		}
	}
	// A shell outside the fence runs it and removes the private TMPDIR after; a kill (the process
	// group) leaves it to the next start's clearing.
	cmd := exec.Command("/bin/sh", "-c", `"$0" -p "$1" bash -c "$2"; rc=$?; rm -rf "$3"; exit $rc`,
		r.fenceBinary(), sbplProfile(s), f.script, tmp)
	cmd.Dir = dir
	cmd.Env = append(f.env, "TMPDIR="+tmp)
	return cmd, nil
}

// fenceTmpRoot is where the private TMPDIRs go (darwinFenceTmpRoot): not under the work root,
// whose path under a long home leaves no room for a socket (#142).
func (r *Runner) fenceTmpRoot() string {
	return darwinFenceTmpRoot(os.Getuid(), r.Config().WorkRoot)
}

// ownPrivateDir makes dir 0700, and refuses it unless it is a real directory of ours: anyone can
// create it first in the shared /private/tmp.
func ownPrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || !ok || int(st.Uid) != os.Getuid() {
		return fmt.Errorf("the fence's temp root %s is not a directory of this user's", dir)
	}
	return os.Chmod(dir, 0o700)
}

// probeAgentSandbox: Claude Code's sandbox on macOS is sandbox-exec, which needs no user namespace.
func (r *Runner) probeAgentSandbox(context.Context) string { return "" }

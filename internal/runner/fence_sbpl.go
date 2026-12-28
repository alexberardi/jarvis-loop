package runner

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
)

// The macOS fence (docs/decisions/2026-10-17-mac-runners.md) is a sandbox-exec profile in SBPL,
// built here without a build tag so its rules are tested on Linux too (fence_darwin.go runs it).

// sbplSpec are the profile's paths, already resolved (sandbox-exec matches real paths: /tmp is
// /private/tmp on macOS).
type sbplSpec struct {
	// ReadOnly are the trees no write may reach (home, the work root, /tmp) but for Writable;
	// Protected are made read-only again inside those; Masked can be neither read nor written.
	ReadOnly, Writable, Protected, Masked []string
	// Readable are single files readable (not writable) again inside Masked.
	Readable []string
}

// sbplProfile is the profile: everything allowed (the host's filesystem, loopback and the
// network, as under bubblewrap), then writes refused under ReadOnly, allowed again under
// Writable, refused again under Protected, then the masks, and last the Readable files read
// through them (the last matching rule wins). The
// keychain's service is refused too: gh and claude keep their logins in the keychain on macOS,
// which `security find-generic-password` would read.
func sbplProfile(s sbplSpec) string {
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n")
	rule := func(action string, paths []string) {
		if len(paths) == 0 {
			return
		}
		b.WriteString("(" + action)
		for _, p := range uniq(paths) {
			b.WriteString("\n  (subpath " + sbplString(p) + ")")
		}
		b.WriteString(")\n")
	}
	rule("deny file-write*", s.ReadOnly)
	rule("allow file-write*", s.Writable)
	rule("deny file-write*", s.Protected)
	rule("deny file-read* file-write*", s.Masked)
	if len(s.Readable) > 0 {
		b.WriteString("(allow file-read*")
		for _, p := range uniq(s.Readable) {
			b.WriteString("\n  (literal " + sbplString(p) + ")")
		}
		b.WriteString(")\n")
	}
	b.WriteString("(deny mach-lookup (global-name \"com.apple.SecurityServer\") (global-name \"com.apple.securityd\"))\n")
	return b.String()
}

// sbplString is s as an SBPL string literal: backslashes and quotes escaped, so a path cannot end
// the string and add rules of its own.
func sbplString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// realPath is p with its symlinks resolved, or cleaned when it does not exist.
func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// unixSocketMax is the longest path a Unix socket can have on macOS (sun_path is 104 bytes with
// its NUL; Linux allows 107). socketRoom is what the fence's TMPDIR must leave under it: tests put
// sockets a level or two down (jarvis-server's "settings-start-1627895190/control.sock" is 38
// bytes), so the fence keeps 50 of them free.
const (
	unixSocketMax = 103
	socketRoom    = 50
)

// checkSocketRoom refuses a fence TMPDIR too long for a socket under it (#142).
func checkSocketRoom(tmp string) error {
	if len(tmp)+socketRoom > unixSocketMax {
		return fmt.Errorf("the fence's TMPDIR %s is %d bytes: a Unix socket under it needs it at most %d (sun_path is %d with its NUL)",
			tmp, len(tmp), unixSocketMax-socketRoom, unixSocketMax+1)
	}
	return nil
}

// darwinFenceTmpRoot is where the macOS fence makes its private TMPDIRs: short enough for a socket
// under them (the work root under a long home is not, #142), per uid (/private/tmp is shared by
// every user) and per work root (each runner clears its own at start). /private/tmp, not its /tmp
// symlink, is the real path sandbox-exec matches.
func darwinFenceTmpRoot(uid int, workRoot string) string {
	sum := sha256.Sum256([]byte(workRoot))
	return fmt.Sprintf("/private/tmp/jl-%d-%x", uid, sum[:4])
}

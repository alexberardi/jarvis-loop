package runner

import (
	"strings"
	"testing"
)

// The macOS profile: writes refused under the read-only trees, allowed under the writable ones,
// refused again under the protected ones, the masks last (the last matching rule wins), the
// keychain's service refused; and a path cannot end its string and add rules of its own.
func TestSBPLProfile(t *testing.T) {
	p := sbplProfile(sbplSpec{
		ReadOnly:  []string{"/Users/a", "/private/tmp"},
		Writable:  []string{"/Users/a/work/1-build", `/Users/a/odd") (allow file-read* (subpath "/`},
		Protected: []string{"/Users/a/work/1-build/.git"},
		Masked:    []string{"/Users/a/.ssh", `/Users/a/back\slash`},
	})
	order := []string{"(version 1)\n(allow default)\n",
		"(deny file-write*\n  (subpath \"/Users/a\")\n  (subpath \"/private/tmp\"))\n",
		"(allow file-write*\n  (subpath \"/Users/a/work/1-build\")\n  (subpath \"/Users/a/odd\\\") (allow file-read* (subpath \\\"/\"))\n",
		"(deny file-write*\n  (subpath \"/Users/a/work/1-build/.git\"))\n",
		"(deny file-read* file-write*\n  (subpath \"/Users/a/.ssh\")\n  (subpath \"/Users/a/back\\\\slash\"))\n",
		`(deny mach-lookup (global-name "com.apple.SecurityServer")`}
	at := 0
	for _, want := range order {
		i := strings.Index(p[at:], want)
		if i < 0 {
			t.Fatalf("profile lacks (or misorders) %q:\n%s", want, p)
		}
		at += i + len(want)
	}
	if strings.Count(p, "\n(allow ") != 2 { // the rules start lines; the escaped path's text does not
		t.Fatalf("a path added a rule:\n%s", p)
	}
	if got := sbplProfile(sbplSpec{}); strings.Contains(got, "subpath") {
		t.Fatalf("empty spec:\n%s", got)
	}
}

// The fence leaves sysctl alone: qemu reads hw.cachelinesize, and where that is denied (Claude
// Code's own seatbelt) it falls back to ctr_el0 and dies with SIGILL before main, so the emulator
// boots only in a fence with no sysctl rule (#36).
func TestSBPLProfileAllowsSysctl(t *testing.T) {
	p := sbplProfile(sbplSpec{ReadOnly: []string{"/Users/a"}, Writable: []string{"/Users/a/w"}, Masked: []string{"/Users/a/.ssh"}})
	if strings.Contains(p, "sysctl") {
		t.Fatalf("the fence has a sysctl rule, which would kill qemu:\n%s", p)
	}
}

// The fence's TMPDIR must leave room for a socket under it: macOS's sun_path is 104 bytes, and
// jarvis-server's tests put control sockets two levels under TMPDIR (#142: the mbp's
// <work_root>/fence-tmp/t<n> left too little). The darwin root is short, per uid and per work root.
func TestFenceTmpFitsASocket(t *testing.T) {
	for _, tc := range []struct {
		tmp string
		ok  bool
	}{
		{"/private/tmp/jl-501-0123abcd/t1234567890", true},
		{"/tmp", true},
		{"/Users/alexanderberardi/.cache/jarvis-loop/work/fence-tmp/t3295017459", false},
	} {
		err := checkSocketRoom(tc.tmp)
		if (err == nil) != tc.ok {
			t.Errorf("checkSocketRoom(%q) = %v, want ok %v", tc.tmp, err, tc.ok)
		}
	}
	long := "/Users/alexanderberardi/.cache/jarvis-loop/work"
	root := darwinFenceTmpRoot(501, long)
	if !strings.HasPrefix(root, "/private/tmp/jl-501-") || root == darwinFenceTmpRoot(501, long+"2") || root == darwinFenceTmpRoot(502, long) {
		t.Errorf("root %q is not per uid and work root under /private/tmp", root)
	}
	if err := checkSocketRoom(root + "/t1234567890"); err != nil {
		t.Error(err)
	}
}

// #251: a Readable file is allowed for reading after the masks (the last matching rule wins), as
// one literal path, not its tree.
func TestSBPLProfileReadableAfterMask(t *testing.T) {
	p := sbplProfile(sbplSpec{Masked: []string{"/Users/a/.config/loop"}, Readable: []string{"/Users/a/.config/loop/g.env"}})
	mask, show := strings.Index(p, `(deny file-read* file-write*`), strings.Index(p, "(allow file-read*\n  (literal \"/Users/a/.config/loop/g.env\"))\n")
	if mask < 0 || show < mask {
		t.Fatalf("want the mask, then the file readable after it:\n%s", p)
	}
}

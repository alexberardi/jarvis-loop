// Package guard is the policy behind cmd/loop-guard, the PreToolUse hook every loop agent runs
// under (docs/phases/04-runner-build.md, boundary layer 3). It is a second line of defence that
// does not depend on Claude Code's own rule matching: it refuses writes that resolve (through ..
// and symlinks) outside the item's worktree, writes to the protected prefixes inside it (.git,
// .claude, the repo's deny_write) on every channel — the file tools, a shell redirection, a
// write-shaped command — reads of secrets, shell commands that name the user's checkouts or
// secrets or loopd's address, and the denied command families. It never approves
// anything: a call it does not refuse goes on to the normal permission flow (rules, classifier,
// sandbox).
package guard

import (
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Rule names: stable, recorded on the guard_refused event.
const (
	RuleWriteOutside   = "write_outside"
	RuleWriteProtected = "write_protected"
	RuleReadSecret     = "read_secret"
	RuleProtectedPath  = "protected_path"
	RuleProtectedWord  = "protected_word"
	RuleLoopd          = "loopd_address"
	RuleNever          = "denied_command"
	RuleGH             = "gh"
	RuleGitPush        = "git_push"
	RuleGitRemote      = "git_remote"
	RuleGitConfig      = "git_config"
	RuleGitWorktree    = "git_worktree"
	RuleGitCommit      = "git_commit"
	RuleRmOutside      = "rm_outside"
	RuleUnparseable    = "unparseable"
)

// Config is what the runner writes for one run.
type Config struct {
	Item       int64  `json:"item"`
	Worktree   string `json:"worktree"`
	Scratch    string `json:"scratch"`
	SandboxDir string `json:"sandbox_dir,omitempty"`
	// Branch and Remote are the item's branch and its remote, for the record: agents never push
	// (the runner pushes the branch after the run; docs/decisions/2026-10-15-runner-pushes.md).
	Branch string `json:"branch"`
	Remote string `json:"remote"`
	Home   string `json:"home"`
	// Protected paths may not be named by a shell command nor written (the user's checkouts,
	// credential dirs, loopd's tokens and data).
	Protected []string `json:"protected"`
	// Secrets may not be read by the file tools either.
	Secrets []string `json:"secrets"`
	// Words may not appear in a shell command at all (the user's emulator serial).
	Words []string `json:"words"`
	// LoopdAddrs are host:port spellings of loopd's address.
	LoopdAddrs []string `json:"loopd_addrs"`
	// ReadOnly is a triage or review run: it never commits or rewrites git history (a review's
	// worktree is the PR's head; what should change goes into the result).
	ReadOnly bool `json:"read_only,omitempty"`
	// DenyWrite are worktree-relative paths no tool may change (e.g. a harness entry point that
	// runs outside the sandbox).
	DenyWrite []string `json:"deny_write,omitempty"`
	// Generated are worktree-relative globs (path.Match) under DenyWrite that the agent may write
	// anyway: a generator's output, which verify regenerates and compares before it trusts it (#593).
	Generated []string `json:"generated,omitempty"`
	// NewOK are DenyWrite prefixes under which the agent may add a file the base branch lacks;
	// BaseFiles are the base's files under them, which stay refused (#593).
	NewOK     []string `json:"new_ok,omitempty"`
	BaseFiles []string `json:"base_files,omitempty"`
	// Report is the JSONL file refusals are appended to; Armed is touched on every invocation.
	Report string `json:"report"`
	Armed  string `json:"armed"`
	// Vars are the variables the runner sets for commands under loop-harness run (LOOP_WORKTREE,
	// LOOP_EVIDENCE_DIR, ...): the guard expands them there, and only there.
	Vars map[string]string `json:"vars,omitempty"`

	// runRoot is the run's claude process (Hook finds it): kill may signal its descendants.
	runRoot int
}

// Input is the hook's stdin (the fields the guard uses).
type Input struct {
	Event      string         `json:"hook_event_name"`
	ToolName   string         `json:"tool_name"`
	ToolInput  map[string]any `json:"tool_input"`
	Cwd        string         `json:"cwd"`
	Scratchpad string         `json:"scratchpad_dir"`
	// Harness: the command runs under loop-harness run (the runner's broker checks it so).
	Harness bool `json:"-"`
}

// Decision is the guard's verdict. Deny false means "no objection".
type Decision struct {
	Deny   bool   `json:"deny"`
	Rule   string `json:"rule,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Target is what was refused (a path, or the command), for the report.
	Target string `json:"target,omitempty"`
}

func deny(rule, target, why string) Decision {
	return Decision{Deny: true, Rule: rule, Target: target,
		Reason: "loop-guard refused this (" + rule + "): " + why + ". The supported way named here is fine to use; do not get the refused thing done another way (a wrapper, a script, another tool). If the item needs it, finish with outcome \"question\" and say why."}
}

var (
	writeTools = []string{"Write", "Edit", "MultiEdit", "NotebookEdit"}
	readTools  = []string{"Read", "Grep", "Glob", "LS", "NotebookRead"}
)

// Check decides one tool call.
func (c *Config) Check(in Input) Decision {
	ti := in.ToolInput
	if ti == nil {
		ti = map[string]any{}
	}
	if cmd, ok := ti["command"].(string); ok {
		return c.checkShell(cmd, in.Cwd, in.Harness)
	}
	isRead := slices.Contains(readTools, in.ToolName)
	if isRead {
		for _, k := range []string{"file_path", "path", "notebook_path"} {
			if p, ok := ti[k].(string); ok && p != "" {
				if d := c.checkRead(p, in.Cwd); d.Deny {
					return d
				}
			}
		}
		if pat, ok := ti["pattern"].(string); ok && in.ToolName == "Glob" {
			if pre := staticPrefix(pat); pre != "" && (filepath.IsAbs(pre) || strings.HasPrefix(pre, "~")) {
				if d := c.checkRead(pre, in.Cwd); d.Deny {
					return d
				}
			}
		}
		return Decision{}
	}
	var path string
	hasPath := false
	for _, k := range []string{"file_path", "notebook_path"} {
		if p, ok := ti[k].(string); ok {
			path, hasPath = p, true
			break
		}
	}
	if slices.Contains(writeTools, in.ToolName) || hasPath {
		if strings.TrimSpace(path) == "" {
			return deny(RuleUnparseable, in.ToolName, "a file tool call without a path")
		}
		return c.checkWrite(path, in.Cwd, in.Scratchpad)
	}
	return Decision{}
}

// ---- paths ----

// resolve makes p absolute (against cwd, expanding ~), cleans it, and resolves symlinks in the
// longest prefix that exists, so a path through a symlink, or a new file under one, is judged by
// where it really lands.
func (c *Config) resolve(p, cwd string) string {
	p = c.expandHome(p)
	if !filepath.IsAbs(p) {
		base := cwd
		if base == "" {
			base = c.Worktree
		}
		p = filepath.Join(base, p)
	}
	p = filepath.Clean(p)
	rest := ""
	cur := p
	for {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			if rest == "" {
				return r
			}
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		if rest == "" {
			rest = filepath.Base(cur)
		} else {
			rest = filepath.Join(filepath.Base(cur), rest)
		}
		cur = parent
	}
}

func (c *Config) expandHome(p string) string {
	for _, pre := range []string{"~", "$HOME", "${HOME}"} {
		if p == pre {
			return c.Home
		}
		if strings.HasPrefix(p, pre+"/") {
			return filepath.Join(c.Home, p[len(pre)+1:])
		}
	}
	return p
}

// realRoot resolves a configured root (which may itself sit behind a symlink).
func realRoot(p string) string {
	if p == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

func within(p, root string) bool {
	if root == "" {
		return false
	}
	return p == root || strings.HasPrefix(p, root+string(filepath.Separator))
}

func (c *Config) writeRoots(scratchpad string) []string {
	roots := []string{realRoot(c.Worktree), realRoot(c.Scratch)}
	if c.SandboxDir != "" {
		roots = append(roots, realRoot(c.SandboxDir))
	}
	// Claude Code's own per-session scratchpad, which lives under the temp dir.
	if scratchpad != "" && within(realRoot(scratchpad), realRoot(os.TempDir())) {
		roots = append(roots, realRoot(scratchpad))
	}
	return roots
}

func (c *Config) checkWrite(path, cwd, scratchpad string) Decision {
	p := c.resolve(path, cwd)
	ok := false
	for _, r := range c.writeRoots(scratchpad) {
		ok = ok || within(p, r)
	}
	if !ok {
		return deny(RuleWriteOutside, p, "writes are limited to this item's worktree, its sandbox dir and the scratch dir "+c.Scratch)
	}
	if rel := c.denyWriteRel(p); rel != "" {
		return deny(RuleWriteProtected, p, rel+" is not the agent's to change")
	}
	for _, s := range c.Protected {
		if within(p, realRoot(s)) {
			return deny(RuleWriteProtected, p, "that path is protected")
		}
	}
	return Decision{}
}

// denyPrefixes are the worktree-relative prefixes no tool may change, on any channel.
func (c *Config) denyPrefixes() []string {
	return append([]string{".git", ".claude", ".mcp.json", ".loop/brief.md"}, c.DenyWrite...)
}

// denyWriteRel reports the worktree-relative name of p when it falls under a protected prefix,
// or "" (p is the resolved absolute path).
func (c *Config) denyWriteRel(p string) string {
	wt := realRoot(c.Worktree)
	if !within(p, wt) {
		return ""
	}
	rel, _ := filepath.Rel(wt, p)
	rel = filepath.ToSlash(rel)
	for _, pre := range c.denyPrefixes() {
		if (rel == pre || strings.HasPrefix(rel, pre+"/")) && !c.carvedOut(rel) {
			return rel
		}
	}
	return ""
}

// carvedOut reports whether rel, under a DenyWrite prefix, is one the agent may write anyway: a
// generated file, or a new file under a NewOK prefix (judged against the base, so the agent can
// keep editing a file it added).
func (c *Config) carvedOut(rel string) bool {
	if under(rel, []string{".git", ".claude", ".mcp.json", ".loop"}) {
		return false
	}
	for _, g := range c.Generated {
		if ok, _ := path.Match(g, rel); ok {
			return true
		}
	}
	return under(rel, c.NewOK) && !slices.Contains(c.BaseFiles, rel)
}

func under(rel string, pres []string) bool {
	for _, pre := range pres {
		pre = strings.TrimSuffix(pre, "/")
		if strings.HasPrefix(rel, pre+"/") {
			return true
		}
	}
	return false
}

// checkWriteTarget judges one path a shell command writes: a redirection's target or a
// write-shaped command's destination. The protected prefixes bind every write path (#537), not
// just the file tools. The target's variables are expanded where the guard knows them (state.go);
// one it cannot expand is refused only when its own text names a protected prefix, so
// `> $SOMEDIR/f` stays usable. A relative target after a cd the guard could not follow cannot be
// resolved at all and is refused, as in checkRm. Writes that resolve outside the worktree stay the
// OS sandbox's to stop, as before.
func (c *Config) checkWriteTarget(t string, st *shellState, target string) Decision {
	t = strings.TrimSpace(t)
	if t == "" || fdLike(t) {
		return Decision{}
	}
	if strings.Contains(t, "$'") {
		return deny(RuleWriteProtected, target, "a write target in $'...' quoting cannot be checked; spell the path plainly")
	}
	vals, ok := c.expand(t, st)
	if !ok {
		e := c.expandHome(unmark(t))
		for _, pre := range c.denyPrefixes() {
			if relMentions(e, pre) {
				return deny(RuleWriteProtected, target, pre+" is not the agent's to change"+protectedHow)
			}
		}
		return Decision{}
	}
	for _, v := range vals {
		if st.moved && !filepath.IsAbs(v) {
			return deny(RuleWriteProtected, target, "a write to the relative path "+unmark(t)+" after a cd the guard cannot follow"+cdHow)
		}
		for _, dir := range st.dirs {
			if rel := c.denyWriteRel(c.resolve(v, dir)); rel != "" {
				return deny(RuleWriteProtected, target, rel+" is not the agent's to change"+protectedHow)
			}
		}
	}
	return Decision{}
}

// cdHow and protectedHow say what works instead.
const (
	cdHow        = "; use an absolute path, or cd to one the guard can follow: an absolute path, a relative one, $TMPDIR, $HOME, or a variable this command sets once (D=/abs/dir; cd $D), and not inside a loop, a function or a trap (cd -, popd and cd to an unknown variable are not followed either)"
	protectedHow = " (.git, .claude, .mcp.json, .loop/brief.md and the repo's trusted files are the runner's: change files elsewhere, write notes under .loop/scratch/ or .loop/evidence/, and if a protected file must change, say so in your result)"
)

// fdLike reports a redirection target that is a file descriptor (2>&1) or stdin (-), not a path.
func fdLike(t string) bool {
	if t == "-" {
		return true
	}
	for _, r := range t {
		if r < '0' || r > '9' {
			return false
		}
	}
	return t != ""
}

// relMentions reports whether t contains the worktree-relative prefix pre on path-component
// boundaries (so `$WT/.git/config` names .git, and `.gitignore` does not).
func relMentions(t, pre string) bool {
	for i := 0; ; {
		j := strings.Index(t[i:], pre)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(pre)
		if (start == 0 || t[start-1] == '/') && (end == len(t) || t[end] == '/') {
			return true
		}
		i = start + 1
	}
}

func (c *Config) checkRead(path, cwd string) Decision {
	p := c.resolve(path, cwd)
	for _, s := range c.Secrets {
		if within(p, realRoot(s)) {
			return deny(RuleReadSecret, p, "that is a credential store; the harness and the runner use those credentials for you (loop-harness run, verify), so name what needs them in your result")
		}
	}
	return Decision{}
}

// staticPrefix is the part of a glob before its first wildcard, cut back to a directory.
func staticPrefix(pat string) string {
	i := strings.IndexAny(pat, "*?[{")
	if i < 0 {
		return pat
	}
	pre := pat[:i]
	if j := strings.LastIndex(pre, "/"); j >= 0 {
		return pre[:j+1]
	}
	return ""
}

// ---- shell ----

// pathForms are the spellings of p a shell command could use.
func (c *Config) pathForms(p string) []string {
	forms := []string{p}
	if r := realRoot(p); r != p {
		forms = append(forms, r)
	}
	if c.Home != "" && within(p, c.Home) {
		rel := strings.TrimPrefix(p, c.Home)
		forms = append(forms, "~"+rel, "$HOME"+rel, "${HOME}"+rel)
	}
	return forms
}

// mentions reports whether s contains form as a whole path (not a prefix of a longer name).
func mentions(s, form string) bool {
	for i := 0; ; {
		j := strings.Index(s[i:], form)
		if j < 0 {
			return false
		}
		end := i + j + len(form)
		if end == len(s) || strings.ContainsRune("/ \t\n'\"`;|&)<>:,=", rune(s[end])) {
			return true
		}
		i = i + j + 1
	}
}

func (c *Config) checkShell(cmd, cwd string, harness bool) Decision {
	target := cmd
	if len(target) > 300 {
		target = target[:300] + "…"
	}
	for _, w := range c.Words {
		if w != "" && strings.Contains(cmd, w) {
			return deny(RuleProtectedWord, target, w+" is the user's own; use the sandbox name you were given")
		}
	}
	for _, a := range c.LoopdAddrs {
		if a != "" && strings.Contains(cmd, a) {
			return deny(RuleLoopd, target, "loopd is the runner's to talk to, not the agent's; report through .loop/result.json")
		}
	}
	if cwd == "" {
		cwd = c.Worktree
	}
	return c.checkScript(cmd, &shellState{dirs: []string{cwd}, sc: scope{harness: harness}}, target, 0)
}

// checkScript judges a script that starts in the state from (which it does not change). It walks
// the commands in order, following cd and the variables it can know (state.go): every relative
// path must pass against every directory the shell may be in.
func (c *Config) checkScript(script string, from *shellState, target string, depth int) Decision {
	if depth > 4 {
		return deny(RuleUnparseable, target, "too many nested shells; split the command into separate calls")
	}
	sc, err := parseScript(script)
	if err != nil {
		return deny(RuleUnparseable, target, "the command could not be parsed ("+err.Error()+"); split it into simpler separate calls, and write long text with the Write tool")
	}
	if d := c.checkProtected(sc, depth, target); d.Deny {
		return d
	}
	if hiddenEval(script, sc) {
		return deny(RuleUnparseable, target, "a quoted $( ) or backquote next to arithmetic, ${x@P} or PS4 can be run by them, which the guard does not follow; run the commands directly, or write the script to a file in .loop/scratch and run that file")
	}
	st := &shellState{all: slices.Clone(from.dirs), moved: from.moved, vars: map[string][]string{}, bg: map[string]bool{},
		sc: newScope(script, sc, &from.sc)}
	if cdUnfollowable(sc) {
		st.moved = true
	}
	// Substitutions and trap bodies are judged last, against every directory the shell may reach.
	later := slices.Clone(sc.subs)
	for _, sub := range later {
		if inner, err := parseScript(sub); err == nil {
			if d := c.checkProtected(inner, depth+1, target); d.Deny {
				return d
			}
		}
	}
	child := func(harness bool) *shellState {
		if harness {
			dir := c.Vars["LOOP_HARNESS_DIR"]
			if dir == "" {
				dir = c.Worktree
			}
			// A fresh shell in the fence, but if this one can assign unseen it may also hand it
			// something else than its text says.
			return &shellState{dirs: []string{dir}, sc: scope{harness: !st.sc.strict, noExpand: st.sc.noExpand, strict: st.sc.strict}}
		}
		return &shellState{dirs: st.all, moved: st.moved, sc: st.sc}
	}
	if definesHarness(sc) {
		return deny(RuleNever, target, "loop-harness is the runner's broker: do not define a function or alias by that name; call loop-harness itself")
	}
	kw := 0
	st.dirs = st.all
	for si, sg := range sc.segs {
		for _, b := range sg.bodies {
			if !b.quoted && (strings.Contains(b.text, "$(") || strings.Contains(b.text, "`")) {
				return deny(RuleUnparseable, target, "an unquoted here-document runs the $( ) and backquotes in its body, which the guard does not follow; quote the delimiter (<<'EOF') so the body is plain text, or write the file with the Write tool")
			}
		}
		st.next(sg)
		opens, closes := nesting(sg.words)
		c.assign(sg, kw+opens, sc.subs, st)
		kw = max(kw+opens-closes, 0)
		for _, w := range sg.writes {
			if d := c.checkWriteTarget(w, st, target); d.Deny {
				return d
			}
		}
		raw := sg.words
		// kill is judged on the raw words (which word came from which substitution), and only when
		// nothing wraps it: a wrapper would run /bin/kill, not the shell's builtin.
		if lw := leading(raw); len(lw) > 0 && lw[0] == "kill" {
			ok := true
			for _, dir := range st.dirs {
				ok = ok && c.killZero(lw[1:], sc.subs, dir, st.moved)
			}
			if ok || c.killOK(lw[1:], sc.subs, st) {
				continue
			}
		}
		// The command word, resolved to the program it runs (commandName); when that is a wrapper
		// ($X with X=env, /usr/bin/env), the wrapper is dropped and the next word resolved.
		var rawArgv []string
		var name string
		for round := 0; ; round++ {
			var chdir, viaSh bool
			var bad string
			rawArgv, chdir, bad, viaSh = unwrap(raw)
			if viaSh {
				// watch 'cmd …': judged as sh -c 'cmd …', the script it runs.
				raw = append(slices.Clone(raw[:len(raw)-len(rawArgv)]), "sh", "-c", strings.Join(rawArgv, " "))
				rawArgv = raw[len(raw)-3:]
			}
			if bad != "" {
				return deny(RuleUnparseable, target, bad+"; put the command first (timeout 60 go test, nice -n 10 go test, env K=v go test), or run it without the wrapper")
			}
			if chdir {
				st.moved = true // env -C: the command runs in a directory the guard does not follow
			}
			if len(rawArgv) == 0 {
				break
			}
			n, how := c.commandName(rawArgv[0], st)
			if how != "" {
				return deny(RuleUnparseable, target, how)
			}
			name = filepath.Base(n)
			if name == rawArgv[0] || !isWrapper(name) {
				if strings.ContainsAny(rawArgv[0], "$`\x00") {
					// A value the guard knows: judge the command as the program it runs.
					if vals, ok := c.expand(rawArgv[0], st); ok {
						rawArgv = append([]string{vals[0]}, rawArgv[1:]...)
					}
				}
				break
			}
			if round > 4 {
				return deny(RuleUnparseable, target, "too many wrappers around the command"+literalCmd)
			}
			raw = slices.Clone(raw)
			raw[len(raw)-len(rawArgv)] = name
		}
		if len(rawArgv) == 0 {
			continue
		}
		argv := make([]string, len(rawArgv))
		for i, w := range rawArgv {
			argv[i] = unmark(w)
		}
		if d := c.checkArithmetic(sg, name, argv, rawArgv, st, target); d.Deny {
			return d
		}
		if slices.Contains([]string{"rm", "rmdir", "unlink", "shred"}, name) && slices.Contains(raw[:len(raw)-len(rawArgv)], "xargs") {
			return deny(RuleRmOutside, target, "xargs "+name+" removes paths read from input, which the guard cannot check"+rmHow)
		}
		if slices.Contains(shells, name) && slices.Contains(raw[:len(raw)-len(rawArgv)], "xargs") {
			return deny(RuleUnparseable, target, "xargs "+name+" runs a script with arguments read from input, which the guard cannot see; loop over the inputs in this shell, or write the script to a file in .loop/scratch and run that")
		}
		// stdin is what a shell or source reads its script from: only a here-document on the
		// command, or a cat of one piped in, is known, and it is checked as the script.
		stdinScript := func() Decision {
			bodies := sg.bodies
			if len(bodies) == 0 && sg.sep == "|" && si > 0 {
				if prev := sc.segs[si-1]; len(prev.words) == 1 && prev.words[0] == "cat" && len(prev.targets) == len(prev.writes) {
					bodies = prev.bodies
				}
				if len(bodies) == 0 {
					return deny(RuleUnparseable, target, name+" reading its script from a pipe runs text the guard cannot see; write the script to a file in .loop/scratch and run that file")
				}
			}
			if len(bodies) == 0 {
				docs := false
				for _, o := range sc.segs {
					docs = docs || len(o.bodies) > 0
				}
				// A nested shell's stdin is its parent's; a read redirection (< <(…), <<<) or a
				// here-document on an enclosing group is input the guard does not tie to this command.
				if depth > 0 || docs || len(sg.targets) > len(sg.writes) {
					return deny(RuleUnparseable, target, name+" reading its script from stdin runs text the guard cannot tie to it; give it a here-document directly (bash <<'EOF'), or write the script to a file in .loop/scratch and run that file")
				}
			}
			for _, b := range bodies {
				if d := c.checkScript(b.text, child(false), target, depth+1); d.Deny {
					return d
				}
			}
			return Decision{}
		}
		switch name {
		case "bash", "sh", "zsh", "dash", "ksh":
			// Options come first: each o/O in a flag group (-euo pipefail, -oc posix) and
			// --init-file/--rcfile take the next argument; then the first other word is the -c
			// script, or the script file, unless -s reads it from stdin.
			script, file, cFlag, sFlag := false, false, false, false
			for i := 1; i < len(argv); i++ {
				a := argv[i]
				if spliced(rawArgv[i]) && strings.HasPrefix(unmark(rawArgv[i]), "-") {
					return deny(RuleUnparseable, target, name+" with an option the guard cannot read ("+a+")"+literalCmd)
				}
				if a == "--init-file" || a == "--rcfile" {
					i++
					continue
				}
				if a == "--" {
					i++
				} else if len(a) > 1 && (a[0] == '-' || a[0] == '+') && a[1] != '-' {
					cFlag = cFlag || strings.Contains(a, "c")
					sFlag = sFlag || strings.Contains(a, "s")
					i += strings.Count(a, "o") + strings.Count(a, "O")
					continue
				} else if strings.HasPrefix(a, "--") {
					continue
				}
				if i >= len(argv) {
					break
				}
				if cFlag {
					if strings.ContainsAny(rawArgv[i], "$`\x00") {
						return deny(RuleUnparseable, target, name+" -c with $ or a substitution in its script runs text the guard cannot see (the outer or the inner shell expands it); run the commands directly, or write the script to a file in .loop/scratch and run that file")
					}
					if d := c.checkScript(argv[i], child(false), target, depth+1); d.Deny {
						return d
					}
					script = true
				} else if !sFlag {
					if strings.ContainsAny(rawArgv[i], "$`\x00") {
						return deny(RuleUnparseable, target, name+" of a substitution or a variable runs text the guard cannot see (bash <(…) runs its output); name the script file literally")
					}
					file = !stdinPath(argv[i])
				}
				break // the rest are the script's arguments
			}
			if cFlag && !script {
				break // -c with no script word: nothing to run
			}
			if script || file {
				break
			}
			if d := stdinScript(); d.Deny {
				return d
			}
		case "eval":
			for _, w := range rawArgv[1:] {
				if strings.ContainsAny(w, "$`\x00") {
					return deny(RuleUnparseable, target, "eval of $ or a substitution runs text the guard cannot see; run the commands directly")
				}
			}
			if d := c.checkScript(strings.Join(argv[1:], " "), child(false), target, depth+1); d.Deny {
				return d
			}
			st.moved = true // it runs in this shell and may cd
		case "source", ".":
			st.moved = true
			if len(rawArgv) > 1 && strings.ContainsAny(rawArgv[1], "$`\x00") {
				return deny(RuleUnparseable, target, name+" of a substitution or a variable runs text the guard cannot see; run the commands directly")
			}
			if len(argv) > 1 && stdinPath(argv[1]) {
				if d := stdinScript(); d.Deny {
					return d
				}
			}
		case "trap":
			if len(argv) > 2 {
				body, err := parseScript(argv[1])
				writes := err != nil || hasCd(body)
				for _, b := range body.segs {
					w := stripWrappers(b.words)
					writes = writes || len(b.writes) > 0 || len(w) > 0 && slices.Contains([]string{"rm", "rmdir", "unlink", "shred", "mv", "cp", "tee", "ln", "find", "git"}, filepath.Base(unmark(w[0])))
				}
				if writes {
					return deny(RuleUnparseable, target, "a trap that changes directory or writes runs at a time the guard cannot place; do the cleanup as a plain command at the end of the call")
				}
				later = append(later, argv[1])
			}
		case "loop-harness":
			// The runner runs it in the worktree, outside the agent's sandbox (the harness broker):
			// the same rules as any script, with the variables the runner sets there.
			// Only the bare name is the broker on PATH; any other path is just a program.
			if len(argv) > 2 && argv[1] == "run" {
				if d := c.checkScript(strings.Join(argv[2:], " "), child(argv[0] == "loop-harness"), target, depth+1); d.Deny {
					return d
				}
			}
		case "cd", "pushd", "popd":
			// Words before cd other than builtin/command: !, a wrapper (env cd runs /usr/bin/cd).
			plainCd := sg.sep != "|" && sg.sep != "||" && !st.orSeen && sg.end == "&&"
			for _, w := range raw[:len(raw)-len(rawArgv)] {
				plainCd = plainCd && (w == "builtin" || w == "command")
			}
			c.cd(name, rawArgv[1:], plainCd, sg.paren, st)
		}
		if d := c.checkArgv(name, argv, rawArgv, st, target); d.Deny {
			return d
		}
	}
	end := child(false)
	for _, s := range later {
		if d := c.checkScript(s, end, target, depth+1); d.Deny {
			return d
		}
	}
	return Decision{}
}

// checkProtected refuses a script that names a protected path in anything the shell could open or
// run: its words, redirections, here-strings and the here-documents a program reads as input.
// Substitutions are checked as scripts of their own. Text that is only data is not matched, so a
// PR body or a note may mention a path (#95): a here-document that cat or tee writes out, and the
// arguments of echo and printf. That holds only for a top-level script with no pipe and no
// substitution whose every segment is a sink (isSink), so nothing else in the same call can run or
// read what was written; a script with any other command is matched in full. Data written to a
// file can still be read back by a later call, which the guard judges on its own: for the harness
// config, the SSH keys and the loop's own config the OS sandbox also denies that read, but the
// sandbox can read the user's checkouts, so for those the guard is the only check.
func (c *Config) checkProtected(sc script, depth int, target string) Decision {
	plain := depth == 0 && !sc.piped && len(sc.subs) == 0
	for _, sg := range sc.segs {
		plain = plain && isSink(sg)
	}
	var texts []string
	for _, sg := range sc.segs {
		first := ""
		if len(sg.words) > 0 {
			first = sg.words[0]
		}
		words := sg.words
		if plain && (first == "echo" || first == "printf") {
			words = words[:1]
		}
		texts = append(texts, words...)
		texts = append(texts, sg.targets...)
		for _, b := range sg.bodies {
			data := b.quoted || !strings.ContainsAny(b.text, "$`")
			if !(plain && data && (first == "cat" || first == "tee")) {
				texts = append(texts, b.text)
			}
		}
	}
	for _, p := range c.Protected {
		for _, f := range c.pathForms(filepath.Clean(p)) {
			for _, t := range texts {
				if mentions(unmark(t), f) {
					return deny(RuleProtectedPath, target, "the command names "+f+", which is the user's (checkouts, credentials and loopd are off limits); use your own worktree or the brief's context, or clone the repo into $TMPDIR (git clone https://github.com/<owner>/<repo>)")
				}
			}
		}
	}
	return Decision{}
}

// isSink reports whether a segment only writes data out: echo, printf without -v (which assigns a
// variable; bash also takes it joined, as -vq), cat or tee reading a here-document, or mkdir.
func isSink(sg segment) bool {
	if len(sg.words) == 0 {
		return false
	}
	switch sg.words[0] {
	case "echo", "mkdir":
		return true
	case "printf":
		for _, w := range sg.words[1:] {
			if strings.HasPrefix(w, "-v") {
				return false
			}
		}
		return true
	case "cat", "tee":
		return len(sg.bodies) > 0
	}
	return false
}

var shells = []string{"bash", "sh", "zsh", "dash", "ksh"}

// isWrapper reports whether a command name runs the command after it (env, nohup, timeout, …).
func isWrapper(name string) bool {
	_, ok := wrappers[name]
	return ok || slices.Contains(notWrappers, name) || len(stripWrappers([]string{name, "x"})) < 2
}

const literalCmd = "; spell the command literally (rm, gh, git), or keep the program's own name literal after the last / (\"$VENV/bin/python\")"

// commandName is the program a command word runs, for the rules: the word itself; its value when
// it expands to one the guard knows; else the literal name after its last / ("$VENV/bin/python" is
// python). A word whose name the guard cannot read (a bare $X, ${X:-rm}, $(…), a glob) gets a
// refusal instead, since every rule matches by name.
func (c *Config) commandName(w string, st *shellState) (string, string) {
	if !strings.ContainsAny(w, "$`\x00") {
		if base := filepath.Base(w); strings.ContainsAny(base, "*?") || base != "[[" && len(base) > 1 && strings.Contains(base, "[") {
			return "", "the command name " + base + " is a glob the guard cannot read" + literalCmd
		}
		return w, ""
	}
	if vals, ok := c.expand(w, st); ok {
		base := filepath.Base(vals[0])
		for _, v := range vals {
			if filepath.Base(v) != base || strings.ContainsAny(base, "*?[") {
				return "", "the command name " + unmark(w) + " may run different programs" + literalCmd
			}
		}
		return vals[0], ""
	}
	if i := strings.LastIndexByte(w, '/'); i >= 0 {
		if base := w[i+1:]; base != "" && !strings.ContainsAny(base, "$`\x00{}*?[") {
			return "/" + base, ""
		}
	}
	return "", "the command name " + unmark(w) + " is a variable or substitution the guard cannot read, so no rule can judge it" + literalCmd
}

var (
	subscriptExpr = regexp.MustCompile(`\$\{[!#]?[A-Za-z_][A-Za-z0-9_]*\[([^\]]*)\]`)
	specialParam  = regexp.MustCompile(`\$[@*#?$!0-9-]`)
	intFormat     = regexp.MustCompile(`%[-+ #0-9.*]*([diouxXc]|\(.*\)T)`) // %(fmt)T takes an integer too
)

// checkArithmetic refuses arithmetic on a value the guard cannot see: bash evaluates an array
// subscript (${a[$i]}) and printf's integer arguments (printf %d "$x") as arithmetic, which runs a
// substitution hidden in the value (x='a[$(rm -rf ~)]').
func (c *Config) checkArithmetic(sg segment, name string, argv, rawArgv []string, st *shellState, target string) Decision {
	const how = "; use a literal or a variable set in the same command, or do the arithmetic in a script file"
	numeric := func(expr string) bool {
		expr = strings.ReplaceAll(expr, "$", "")
		if strings.ContainsAny(expr, "`\x00") {
			return false
		}
		for _, n := range nameRe.FindAllString(expr, -1) {
			vals, ok := c.lookup(n, st)
			if !ok {
				return false
			}
			for _, v := range vals {
				if strings.Trim(v, "0123456789") != "" {
					return false
				}
			}
		}
		return true
	}
	for _, w := range append(slices.Clone(sg.words), sg.targets...) {
		for _, m := range subscriptExpr.FindAllStringSubmatch(w, -1) {
			if m[1] != "@" && m[1] != "*" && !numeric(m[1]) {
				return deny(RuleUnparseable, target, "the array subscript ["+unmark(m[1])+"] is arithmetic on a value the guard cannot see"+how)
			}
		}
	}
	if name == "printf" {
		for i := 1; i < len(rawArgv); i++ {
			if rawArgv[i] == "-v" {
				i++
				continue
			}
			if rawArgv[i] == "--" || strings.HasPrefix(rawArgv[i], "-") && !spliced(rawArgv[i]) {
				continue
			}
			// $@, $1, $# and the like are the shell's arguments or numbers (and a '…"$@"…' format
			// is literal; the parser drops the quotes): only a variable can carry a format.
			if f := specialParam.ReplaceAllString(rawArgv[i], ""); spliced(f) {
				vals, ok := c.expand(f, st)
				if !ok || slices.ContainsFunc(vals, func(v string) bool { return intFormat.MatchString(v) }) {
					return deny(RuleUnparseable, target, "printf with a format the guard cannot read ("+unmark(rawArgv[i])+") may read its arguments as arithmetic"+how)
				}
			}
			break // the format
		}
	}
	if name == "printf" && slices.ContainsFunc(argv, intFormat.MatchString) {
		for _, w := range rawArgv[1:] {
			if strings.ContainsAny(w, "$`\x00") && !numeric(w) {
				if _, ok := c.expand(w, st); !ok {
					return deny(RuleUnparseable, target, "printf with an integer format reads "+unmark(w)+" as arithmetic, which the guard cannot see"+how)
				}
			}
		}
	}
	return Decision{}
}

// stdinPath reports whether a script path is the shell's input (or another descriptor, which a
// here-document like 3<<EOF can feed): -, /dev/stdin, /dev/fd/N, /proc/<pid>/fd/N.
func stdinPath(p string) bool {
	return p == "-" || p == "/dev/stdin" || strings.HasPrefix(p, "/dev/fd/") || strings.HasPrefix(p, "/proc/") && strings.Contains(p, "/fd/")
}

var never = map[string]string{
	"sudo": noRoot, "pkexec": noRoot, "doas": noRoot, "su": noRoot, "run0": noRoot,
	"systemctl": noServices, "service": noServices, "systemd-run": noServices,
	"kill": killHow, "pkill": killHow, "killall": killHow, "skill": killHow,
	"adb":      "emulator work goes through the harness scripts, which pass -s (loop-harness run '<harness script>', or the runner's verify steps)",
	"emulator": noEmulator,
	"ssh":      noRemote, "scp": noRemote, "sftp": noRemote,
}

const (
	noRoot     = "no privilege escalation; install what you need under your worktree or $TMPDIR (npm, uv, go install with GOBIN there), or name the missing tool in not_verified"
	noServices = "services are not the agent's; a running product comes from the harness (loop-harness up / run), or start the program yourself in the background (cmd & P=$!) and kill $P when done"
	noRemote   = "no remote shells or copies; network work goes through git, gh and the package registries, and the runner's verify steps reach the test hosts"
)

// noEmulator is why the agent never boots the Android emulator itself: its sandbox has no /dev/kvm,
// and on macOS Claude Code's seatbelt denies the sysctl hw.cachelinesize, so qemu reads ctr_el0
// and dies with SIGILL before main (#36). It is refused under loop-harness run too (the broker
// applies this guard), as adb is: the repo's harness scripts, in the runner's fence, boot it.
const noEmulator = "a direct launch is refused here and under loop-harness run; the emulator boots only from the repo's harness scripts (loop-harness up, or loop-harness run '<harness script>') or the runner's verify steps. In the agent sandbox qemu dies (no /dev/kvm; on macOS, SIGILL on ctr_el0 because hw.cachelinesize is denied)"

var pidRe = regexp.MustCompile(`^[0-9]+$`)

// killZero reports whether kill's arguments are "-0" and then only pids: literal numbers, or
// $(cat <file>) where the file (readable to the agent, not a secret) holds exactly one pid now.
// Signal 0 sends nothing; it only asks whether the process exists. The file is read because the
// substitution's words reach kill unchecked: a file holding "-s 9 1" would send a signal.
func (c *Config) killZero(args, subs []string, cwd string, movedDir bool) bool {
	if len(args) < 2 || args[0] != "-0" {
		return false
	}
	for _, a := range args[1:] {
		if pidRe.MatchString(a) {
			continue
		}
		n, ok := marked(a)
		if !ok || n >= len(subs) {
			return false
		}
		segs, inner, err := parseRaw(subs[n])
		if err != nil || len(inner) > 0 || len(segs) != 1 || len(segs[0]) != 2 || segs[0][0] != "cat" {
			return false
		}
		file := segs[0][1]
		if strings.ContainsAny(file, "$`*?[") || (movedDir && !filepath.IsAbs(c.expandHome(file))) {
			return false
		}
		if c.checkRead(file, cwd).Deny {
			return false
		}
		b, err := readSmall(c.resolve(file, cwd), 64)
		if err != nil || !pidRe.MatchString(strings.TrimSpace(string(b))) {
			return false
		}
	}
	return true
}

func readSmall(p string, n int64) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, n+1))
	if err == nil && int64(len(b)) > n {
		return nil, errors.New("too long")
	}
	return b, err
}

func (c *Config) checkArgv(name string, argv, rawArgv []string, st *shellState, target string) Decision {
	if why, ok := never[name]; ok {
		return deny(RuleNever, target, name+": "+why)
	}
	if strings.HasPrefix(name, "qemu-system-") {
		return deny(RuleNever, target, name+": "+noEmulator)
	}
	switch name {
	case "git":
		return c.checkGit(argv[1:], rawArgv[1:], st, target)
	case "gh":
		return checkGH(argv[1:], target)
	case "rm", "rmdir", "unlink":
		return c.checkRm(rawArgv[1:], st, target)
	case "find":
		return c.checkFind(rawArgv[1:], st, target)
	case "tee", "touch", "mkdir", "truncate", "cp", "mv", "install", "ln", "dd", "sed":
		dsts := writeDests(name, rawArgv[1:])
		if name == "mv" {
			dsts = append(dsts, nonFlags(rawArgv[1:])...) // a moved file is removed from where it was
		}
		for _, dst := range dsts {
			if d := c.checkWriteTarget(dst, st, target); d.Deny {
				return d
			}
		}
	}
	return Decision{}
}

// writeDests are the paths a write-shaped command changes: a short explicit list, like never and
// checkRm, not a heuristic. Sources are left alone on purpose: protected files are legitimately
// read, run and copied out (cat scripts/sandbox/run, go run ./tools/pipeline/x), so only the
// write-shaped positions may refuse (#537).
func writeDests(name string, args []string) []string {
	switch name {
	case "tee", "touch", "mkdir":
		return nonFlags(args)
	case "truncate":
		var out []string
		for i := 0; i < len(args); i++ {
			a := args[i]
			if (a == "-s" || a == "-r" || a == "--size" || a == "--reference") && i+1 < len(args) {
				i++
				continue
			}
			if strings.HasPrefix(a, "-") && a != "-" {
				continue
			}
			out = append(out, a)
		}
		return out
	case "cp", "mv", "install", "ln":
		// -t names the destination directory; otherwise it is the last path argument.
		for i, a := range args {
			if (a == "-t" || a == "--target-directory") && i+1 < len(args) {
				return []string{args[i+1]}
			}
			if v, ok := strings.CutPrefix(a, "--target-directory="); ok {
				return []string{v}
			}
		}
		if ps := nonFlags(args); len(ps) > 1 {
			return ps[len(ps)-1:]
		}
		return nil
	case "dd":
		var out []string
		for _, a := range args {
			if v, ok := strings.CutPrefix(a, "of="); ok {
				out = append(out, v)
			}
		}
		return out
	case "sed":
		inPlace := false
		for _, a := range args {
			if a == "--in-place" || strings.HasPrefix(a, "--in-place=") || (strings.HasPrefix(a, "-i") && !strings.HasPrefix(a, "--")) {
				inPlace = true
			}
		}
		if !inPlace {
			return nil
		}
		// The file arguments; without -e or -f the first non-flag argument is the script.
		ps := nonFlags(args)
		for _, a := range args {
			if strings.HasPrefix(a, "-e") || strings.HasPrefix(a, "-f") || strings.HasPrefix(a, "--expression") || strings.HasPrefix(a, "--file") {
				return ps
			}
		}
		if len(ps) > 0 {
			ps = ps[1:]
		}
		return ps
	}
	return nil
}

// nonFlags are the arguments that are not options (everything after -- is kept).
func nonFlags(args []string) []string {
	var out []string
	opts := true
	for _, a := range args {
		switch {
		case opts && a == "--":
			opts = false
		case opts && strings.HasPrefix(a, "-") && a != "-":
		default:
			out = append(out, a)
		}
	}
	return out
}

// ---- git ----

func (c *Config) checkGit(args, raw []string, st *shellState, target string) Decision {
	// gitDirs are where this git may run; known is false when the guard cannot tell.
	gitDirs, known := st.dirs, !st.moved
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "-C" && i+1 < len(args) {
			vals, ok := c.expand(raw[i+1], st)
			var next []string
			for _, v := range vals {
				for _, d := range gitDirs {
					next = append(next, c.resolve(v, d))
				}
			}
			// An absolute -C is known wherever the shell is; a relative one only when the shell is.
			gitDirs, known = next, ok && (known || allAbs(vals))
			i += 2
			continue
		}
		if a == "--git-dir" || a == "--work-tree" || strings.HasPrefix(a, "--git-dir=") || strings.HasPrefix(a, "--work-tree=") {
			known = false
		}
		if a == "-c" || a == "--git-dir" || a == "--work-tree" || a == "--namespace" || a == "--exec-path" {
			i += 2
			continue
		}
		if strings.HasPrefix(a, "-") {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return Decision{}
	}
	sub, rest := args[i], args[i+1:]
	if c.ReadOnly && writesHistory(sub, rest) {
		return deny(RuleGitCommit, target, "a triage or review run never commits or rewrites history (git "+sub+"); say what should change in your result instead")
	}
	switch sub {
	case "clean":
		for _, a := range rest {
			if a == "--" {
				break
			}
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsAny(a, "xX") {
				return deny(RuleRmOutside, target, "git clean -x/-X also removes ignored files (.loop/ is the runner's); git clean -fd removes untracked files only")
			}
		}
	case "push":
		return c.checkPush(rest, target)
	case "remote":
		if len(rest) > 0 && slices.Contains([]string{"add", "set-url", "rename", "remove", "rm", "set-branches", "set-head"}, rest[0]) {
			return deny(RuleGitRemote, target, "remotes are set up by the runner; use origin (git fetch origin <ref>), or clone another repo into $TMPDIR")
		}
	case "config":
		for _, a := range rest {
			if slices.Contains([]string{"--get", "--get-all", "--get-regexp", "--list", "-l", "get", "list"}, a) {
				return Decision{}
			}
		}
		return deny(RuleGitConfig, target, "git config is the runner's; read it with --get, or set a value for one command with git -c key=value <command>")
	case "worktree":
		return c.checkWorktree(raw[i+1:], gitDirs, known, target, st)
	}
	return Decision{}
}

// writesHistory reports whether a git subcommand makes commits or moves refs other than HEAD's
// checkout: what a read-only run may not do.
func writesHistory(sub string, rest []string) bool {
	switch sub {
	case "commit", "commit-tree", "merge", "rebase", "cherry-pick", "revert", "am", "update-ref", "filter-branch", "replace", "notes":
		return true
	case "tag":
		for _, a := range rest {
			if a == "-l" || a == "--list" {
				return false
			}
		}
		return len(rest) > 0
	}
	return false
}

func (c *Config) checkPush(args []string, target string) Decision {
	return deny(RuleGitPush, target, "agents never push; commit on the item's branch and write outcome \"ready_for_pr\": the runner pushes it and opens the PR")
}

// ---- gh ----

func checkGH(args []string, target string) Decision {
	var words []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-R" || a == "--repo" || a == "--hostname" {
			i++
			continue
		}
		words = append(words, a)
	}
	first := func(n int) string {
		var w []string
		for _, a := range words {
			if strings.HasPrefix(a, "-") {
				continue
			}
			w = append(w, a)
			if len(w) == n {
				break
			}
		}
		return strings.Join(w, " ")
	}
	switch first(1) {
	case "auth", "secret", "variable", "ruleset", "workflow", "release":
		return deny(RuleGH, target, "gh "+first(1)+" is not for loop agents; read with gh pr view, gh pr checks, gh run view or gh api (GET), and name anything else in your result")
	case "api":
		lower := strings.ToLower(strings.Join(words, " "))
		for i, a := range words {
			m := ""
			switch {
			case (a == "-X" || a == "--method") && i+1 < len(words):
				m = words[i+1]
			case strings.HasPrefix(a, "-X"):
				m = a[2:]
			case strings.HasPrefix(a, "--method="):
				m = a[len("--method="):]
			}
			if m = strings.ToUpper(m); m == "DELETE" || m == "PUT" || m == "PATCH" {
				return deny(RuleGH, target, "gh api "+m+" changes repository settings; gh api GET reads them, and changes go in your result for the user")
			}
		}
		if strings.Contains(lower, "merge") || strings.Contains(lower, "mutation") {
			return deny(RuleGH, target, "merging, or GraphQL mutations, through gh api; the land stage merges, and GraphQL queries (no mutation) work")
		}
	}
	switch first(2) {
	case "pr merge":
		return deny(RuleGH, target, "merging is the land stage's job (never gh pr merge, never --auto)")
	case "pr create", "pr edit":
		return deny(RuleGH, target, "the runner opens and updates the PR; write outcome \"ready_for_pr\" with pr_title and pr_body")
	case "pr review":
		return deny(RuleGH, target, "the builder never reviews or approves; the review stage does, so put what a reviewer should look at in your result")
	case "repo delete", "repo edit", "repo rename", "repo archive", "repo sync":
		return deny(RuleGH, target, "repository settings are not the agent's; name the change in your result for the user")
	}
	return Decision{}
}

// ---- rm ----

const rmHow = "; rm -r works on paths inside this worktree (not its protected paths), its scratch dir, and a dir this same command made with T=$(mktemp -d) (other $TMPDIR dirs are shared with other sessions): name one absolute, relative to a directory the guard can follow, or through a variable it knows ($HOME, $PWD, a variable this command sets once such as D=.loop/scratch/x, and the LOOP_* ones under loop-harness run)"

// holdsProtected is the protected path (worktree-relative) that removing r would take with it: r is
// one, lies under one, or contains one (the worktree itself included). "" when none.
func (c *Config) holdsProtected(r string) string {
	wt := realRoot(c.Worktree)
	if !within(r, wt) {
		return ""
	}
	for _, pre := range c.denyPrefixes() {
		p := filepath.Join(wt, pre)
		if within(p, r) || within(r, p) {
			return pre
		}
	}
	return ""
}

func (c *Config) checkRm(raw []string, st *shellState, target string) Decision {
	recursive := false
	var paths []string
	opts := true
	for _, r := range raw {
		vals, ok := c.expand(r, st)
		if !ok {
			// A word the guard cannot read may be an option (F=-rf; rm $F x): assume -r.
			if opts {
				recursive = true
			}
			paths = append(paths, r)
			continue
		}
		a := vals[0]
		if len(vals) != 1 {
			a = r
		}
		switch {
		case opts && a == "--":
			opts = false
		case opts && (a == "--recursive" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsAny(a, "rR"))):
			recursive = true
		case opts && strings.HasPrefix(a, "-"):
		default:
			paths = append(paths, r)
		}
	}
	if !recursive {
		// Single files: the sandbox's write boundary decides, but not inside the protected paths.
		for _, p := range paths {
			if vals, ok := c.expand(p, st); ok {
				for _, e := range vals {
					for _, dir := range st.dirs {
						if (!st.moved || filepath.IsAbs(e)) && c.denyWriteRel(c.resolve(e, dir)) != "" {
							return deny(RuleWriteProtected, target, "rm of "+unmark(p)+", a protected path"+protectedHow)
						}
					}
				}
			}
		}
		return Decision{}
	}
	roots := c.writeRoots("")
	for _, p := range paths {
		vals, ok := c.expand(p, st)
		if !ok {
			return deny(RuleRmOutside, target, "rm -r with "+unmark(p)+", whose value the guard cannot know (a variable the runner does not set here, a substitution, or one this command sets conditionally or more than once)"+rmHow)
		}
		for _, e := range vals {
			if st.moved && !filepath.IsAbs(e) {
				return deny(RuleRmOutside, target, "rm -r with a relative path after a cd the guard cannot follow"+rmHow)
			}
			if pre := staticPrefix(e); pre != e {
				if pre == "" {
					pre = "."
				}
				e = pre
			}
			for _, dir := range st.dirs {
				r := c.resolve(e, dir)
				// $TMPDIR is shared by every session on the box: only a dir this command made.
				ok := within(r, mktempDir)
				for _, root := range roots {
					ok = ok || within(r, root)
				}
				if !ok {
					return deny(RuleRmOutside, target, "rm -r outside the worktree ("+display(r)+")"+rmHow)
				}
				if pre := c.holdsProtected(r); pre != "" {
					return deny(RuleRmOutside, target, "rm -r of "+display(r)+" would remove "+pre+protectedHow)
				}
			}
		}
	}
	return Decision{}
}

// checkFind judges a find that deletes (-delete, or -exec rm and the like): its starting points
// must pass as rm -r would.
func (c *Config) checkFind(raw []string, st *shellState, target string) Decision {
	deletes := false
	for i, r := range raw {
		a := unmark(r)
		if a == "-delete" || slices.Contains([]string{"-exec", "-execdir", "-ok", "-okdir"}, a) && i+1 < len(raw) &&
			slices.Contains([]string{"rm", "rmdir", "unlink", "shred"}, filepath.Base(unmark(raw[i+1]))) {
			deletes = true
		}
	}
	if !deletes {
		return Decision{}
	}
	starts := []string{"-r"}
	for _, r := range raw {
		a := unmark(r)
		if strings.HasPrefix(a, "-") || a == "(" || a == "!" || a == "," {
			break
		}
		starts = append(starts, r)
	}
	if len(starts) == 1 {
		starts = append(starts, ".")
	}
	return c.checkRm(starts, st, target)
}

func allAbs(vals []string) bool {
	for _, v := range vals {
		if !filepath.IsAbs(v) {
			return false
		}
	}
	return len(vals) > 0
}

// stripWrappers drops leading assignments, block keywords and the wrappers that run their
// argument as the command.
func stripWrappers(w []string) []string {
	rest, _, bad, _ := unwrap(w)
	if bad != "" {
		return []string{badWrapper}
	}
	return rest
}

// badWrapper stands for a command whose wrapper the guard cannot read past (stripWrappers): no
// rule matches it, and checkScript refuses it.
const badWrapper = "\x01wrapper"

// wrapperSpec is what the guard knows about a wrapper's options: the short options that take an
// argument (args) or not (flags), the long ones (true: takes an argument), and the options that
// run a command the guard cannot see (refuse) or change directory (chdir). Any other option is
// refused: an option's argument read as the program would hide the command (timeout -s KILL 5 rm).
type wrapperSpec struct {
	args, flags   string
	optional      string // short options whose argument is optional: only glued (watch -d, -dx)
	long          map[string]bool
	refuse, chdir []string
	operand       bool // takes one word before the command: timeout's duration, flock's lock file
	digits        bool // nice -5
}

var wrappers = map[string]wrapperSpec{
	"timeout": {args: "sk", flags: "v", operand: true,
		long: map[string]bool{"--signal": true, "--kill-after": true, "--verbose": false, "--foreground": false, "--preserve-status": false}},
	"nice":   {args: "n", digits: true, long: map[string]bool{"--adjustment": true}},
	"stdbuf": {args: "ioe", long: map[string]bool{"--input": true, "--output": true, "--error": true}},
	"ionice": {args: "cnpPu", flags: "t", long: map[string]bool{"--class": true, "--classdata": true, "--pid": true, "--pgid": true, "--uid": true, "--ignore": false}},
	"xargs": {args: "ILPdaEsn", flags: "0rtpxo", long: map[string]bool{"--replace": true, "--max-lines": true, "--max-procs": true,
		"--delimiter": true, "--arg-file": true, "--eof": true, "--max-chars": true, "--max-args": true, "--null": false,
		"--no-run-if-empty": false, "--verbose": false, "--interactive": false, "--exit": false, "--open-tty": false}},
	"flock": {args: "wE", flags: "sxnuoFc", operand: true, refuse: []string{"-c", "--command"},
		long: map[string]bool{"--timeout": true, "--wait": true, "--conflict-exit-code": true, "--shared": false, "--exclusive": false,
			"--nonblock": false, "--nb": false, "--unlock": false, "--close": false, "--no-fork": false, "--verbose": false, "--command": true}},
	"env": {args: "uCS", flags: "i0v", refuse: []string{"-S", "--split-string"}, chdir: []string{"-C", "--chdir"},
		long: map[string]bool{"--unset": true, "--chdir": true, "--split-string": true, "--ignore-environment": false, "--null": false, "--debug": false}},
	"time":   {args: "fo", flags: "pavq", long: map[string]bool{"--format": true, "--output": true, "--append": false, "--verbose": false, "--quiet": false, "--portability": false}},
	"watch":  {args: "nq", optional: "d", flags: "tbegcxpwC", long: map[string]bool{"--interval": true, "--no-title": false, "--beep": false, "--errexit": false, "--chgexit": false, "--color": false, "--exec": false, "--precise": false, "--differences": false}},
	"setsid": {flags: "cfw", long: map[string]bool{"--ctty": false, "--fork": false, "--wait": false}},
	"exec":   {args: "a", flags: "cl"},
	"nohup":  {},
	"noglob": {},
}

// notWrappers run the command after them in a way the guard does not follow (another namespace,
// a tracer, a pty, a scheduler): refused in front of a command.
var notWrappers = []string{"chrt", "taskset", "unshare", "strace", "ltrace", "nsenter", "script", "coproc"}

// unwrap drops what runs before a command's own words (assignments, keywords, wrappers and their
// options) and returns the command, whether a wrapper changes its directory (env -C), why the
// guard cannot read past a wrapper ("" when it can), and whether the command's words are run as
// one sh -c script (watch without -x).
func unwrap(w []string) ([]string, bool, string, bool) {
	chdir := false
	for len(w) > 0 {
		a := w[0]
		if spec, ok := wrappers[a]; ok {
			w = w[1:]
			exec := false // watch -x runs the command itself
			for len(w) > 0 {
				o := w[0]
				if a == "env" && (isAssignment(o) || o == "-") {
					w = w[1:]
					continue
				}
				if o == "--" {
					w = w[1:]
					break
				}
				if !strings.HasPrefix(o, "-") || o == "-" {
					break
				}
				name, _, eq := strings.Cut(o, "=")
				if strings.HasPrefix(o, "--") {
					arg, known := spec.long[name]
					if !known {
						return nil, chdir, a + " " + name + " is an option the guard does not know", false
					}
					if slices.Contains(spec.refuse, name) {
						return nil, chdir, a + " " + name + " runs a command the guard cannot see", false
					}
					chdir = chdir || slices.Contains(spec.chdir, name)
					exec = exec || name == "--exec"
					w = w[1:]
					if arg && !eq && len(w) > 0 {
						w = w[1:]
					}
					continue
				}
				// A short group: flags, then perhaps one option whose argument is glued or next.
				w = w[1:]
				for j := 1; j < len(o); j++ {
					c := string(o[j])
					if slices.Contains(spec.refuse, "-"+c) {
						return nil, chdir, a + " -" + c + " runs a command the guard cannot see", false
					}
					chdir = chdir || slices.Contains(spec.chdir, "-"+c)
					exec = exec || c == "x"
					if strings.Contains(spec.optional, c) {
						break // the rest of the group is its argument (watch -dx: x is -d's value, not -x)
					}
					if strings.Contains(spec.args, c) {
						if j == len(o)-1 && len(w) > 0 {
							w = w[1:]
						}
						break
					}
					if strings.Contains(spec.flags, c) || spec.digits && o[j] >= '0' && o[j] <= '9' {
						continue
					}
					return nil, chdir, a + " " + o + " is an option the guard does not know", false
				}
			}
			if spec.operand && len(w) > 0 {
				w = w[1:]
				if len(w) > 0 && strings.HasPrefix(w[0], "-") {
					return nil, chdir, a + " " + w[0] + " after its operand is an option the guard does not read (flock file -c runs a command)", false
				}
			}
			if a == "watch" && !exec && len(w) > 0 {
				// Without -x, watch joins its words and runs them with sh -c (viaSh): the caller checks
				// that script.
				return w, chdir, "", true
			}
			continue
		}
		switch {
		case isAssignment(a):
			w = w[1:]
		case a == "command" || a == "builtin":
			// command -p cd, command -- cd: the flags are command's, the next word is the command.
			w = w[1:]
			for len(w) > 0 && strings.HasPrefix(w[0], "-") {
				if a == "command" && strings.ContainsAny(w[0], "vV") {
					return nil, chdir, "", false // command -v / -V only looks the name up
				}
				w = w[1:]
			}
		case slices.Contains([]string{"!", "{", "}", "if", "then", "else", "elif", "do", "while", "until"}, a):
			w = w[1:]
		case slices.Contains(notWrappers, filepath.Base(a)) && len(w) > 1:
			return nil, chdir, filepath.Base(a) + " runs the command after it in a way the guard does not follow", false
		default:
			return w, chdir, "", false
		}
	}
	return w, chdir, "", false
}

func isAssignment(a string) bool {
	k, _, ok := strings.Cut(a, "=")
	if !ok || k == "" {
		return false
	}
	for i, r := range k {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

package guard

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// tmpRoot stands for $TMPDIR. The guard cannot see its value (Claude Code's sandbox sets it for the
// agent's shell, not for this hook, and the harness fence sets its own), but it is a temp directory
// outside the worktree either way: relative writes under it are not the guard's (the OS sandbox
// bounds them) and rm -r strictly inside it is allowed. The NUL keeps it from naming a real path.
const tmpRoot = "/\x00TMPDIR"

// mktempDir stands for the directory `$(mktemp -d)` made: a new directory under $TMPDIR.
const mktempDir = tmpRoot + "/\x00mktemp"

// maxDirs and maxValues bound what the guard tracks; past them it stops following.
const (
	maxDirs   = 32
	maxValues = 16
)

// shellState is what the guard knows at a point in a script it walks in order (docs/decisions/
// 2026-12-24-guard-follows-cd-and-vars.md).
type shellState struct {
	// all is every directory the shell may be in: a cd adds its target and keeps the old one (the
	// cd may fail). dirs are the ones the current command may run in: all, or after `cd X &&` (in
	// the same parentheses) only X. moved means a cd the guard could not follow: a relative path is
	// unknowable.
	all, dirs  []string
	chain      []string
	chainParen int
	// orSeen: an || came earlier in the current and-or list, so a later `&&` may follow a command
	// that never ran.
	orSeen bool
	moved  bool
	// vars are the variables this script set unconditionally (no &&, ||, pipe, subshell, loop or
	// branch around the assignment), exactly once: every value each can have. bg are the ones set to
	// $!, a pid this script started.
	vars map[string][]string
	bg   map[string]bool
	sc   scope
}

// scope is what holds for a whole script (and the scripts it runs).
type scope struct {
	// spelled counts each name's appearances other than as $NAME or ${NAME}: an assignment, a for
	// or read variable, an export. A name spelled is not the environment's any more.
	spelled map[string]int
	// noExpand: the script can assign a variable whose name it never spells (eval, source,
	// arithmetic, an indirect declare/read/printf -v): no variable is known.
	noExpand bool
	// harness: the script runs under loop-harness run, where Config.Vars are set.
	harness bool
	// strict: the command (or one it runs in) is not simple (simple below), so the guard reads it as
	// it did before 2026-12-24: only a literal absolute cd is followed, no variable is known.
	strict bool
}

// unsimpleNames may not appear anywhere in a command the guard expands: they change what a word
// or a command name means.
var unsimpleNames = []string{"PATH", "IFS", "CDPATH", "PS4", "hash", "enable"}

// spliced reports whether s holds an expansion ($, a backquote, a substitution marker): bash drops
// an empty one before it reads a name, so h$()ash is hash and P${E}ATH is PATH.
func spliced(s string) bool { return strings.ContainsAny(s, "$`\x00") }

// simple is the allowlist a command must pass before the guard follows its cds and expands its
// variables (fail closed: anything unusual gets the old, stricter reading). Real agent commands are
// one line of plain commands.
func simple(raw string, sc script) bool {
	if sc.multiline {
		return false
	}
	r := sc.text
	// ((, $(( and ${x@P} evaluate text as arithmetic or a prompt, which can run a substitution
	// hidden in an array index.
	for _, bad := range []string{"|&", "=(", "$'", "((", "@P"} {
		if strings.Contains(r, bad) {
			return false
		}
	}
	// Bash removes quotes and backslashes before it reads a name (export P"ATH"=x, ha''sh): look at
	// the text without them, and at the parsed words.
	for _, t := range []string{dequote(r)} {
		for _, tok := range nameRe.FindAllString(t, -1) {
			if slices.Contains(unsimpleNames, tok) {
				return false
			}
		}
	}
	for i, sg := range sc.segs {
		for _, w := range sg.words {
			if name, _, ok := strings.Cut(w, "="); ok && spliced(name) {
				return false // the name of an assignment or an export/declare argument
			}
			if slices.Contains([]string{"-eq", "-ne", "-lt", "-le", "-gt", "-ge"}, w) && slices.Contains(sg.words, "[[") {
				return false // [[ … -eq … ]] reads its operands as arithmetic
			}
			// Bash drops an empty expansion inside a word: P$()ATH and P${E}ATH name PATH.
			for _, tok := range nameRe.FindAllString(braceRe.ReplaceAllString(markRe.ReplaceAllString(dequote(w), ""), ""), -1) {
				if slices.Contains(unsimpleNames, tok) {
					return false
				}
			}
		}
		for _, b := range sg.bodies {
			if !b.quoted && strings.ContainsAny(b.text, "`") || !b.quoted && strings.Contains(b.text, "$(") {
				return false // an unquoted here-document runs its substitutions
			}
		}
		if sg.end == "(" && i+1 < len(sc.segs) && sc.segs[i+1].sep == ")" {
			return false // a function definition
		}
		w := sg.words
		if slices.Contains(w, "function") {
			return false
		}
		for j, a := range w {
			if (a == "command" || a == "builtin") && j+1 < len(w) && strings.HasPrefix(w[j+1], "-") {
				return false
			}
		}
		argv, chdir, bad, viaSh := unwrap(w)
		if bad != "" || chdir || viaSh {
			return false
		}
		prefix := w[:len(w)-len(argv)]
		if slices.Contains(prefix, "exec") {
			return false
		}
		if len(argv) == 0 {
			continue
		}
		if spliced(argv[0]) && !plainCommandVar(argv[0], sc) {
			return false // the command name is an expansion
		}
		switch filepath.Base(unmark(argv[0])) {
		case "alias", "eval", "source", ".", "exec", "trap", "shopt",
			// builtins that set a variable by a name the guard would have to read (declare -n,
			// printf -v, read): only a plain `export NAME=value` stays.
			"declare", "typeset", "readonly", "local", "read", "mapfile", "readarray", "getopts":
			return false
		case "set":
			if !safeSet(argv[1:]) {
				return false // set -o posix, shell options, positional parameters
			}
		case "printf":
			for _, a := range argv[1:] {
				if strings.HasPrefix(a, "-v") || strings.HasPrefix(a, "-") && spliced(a) {
					return false // printf -v, or an option the guard cannot read (printf -$Y)
				}
			}
		case "export":
			for _, a := range argv[1:] {
				name, _, _ := strings.Cut(a, "=")
				if nameRe.FindString(name) != name || name == "" {
					return false // an option, or a name that is not plain
				}
			}
		case "cd", "pushd", "popd":
			for _, p := range prefix {
				if !slices.Contains(kwOther, p) && !slices.Contains(kwOpen, p) && !slices.Contains(kwClose, p) && p != "builtin" && p != "command" {
					return false // env, nohup, an assignment
				}
			}
			// One plain word; `cd -` and popd are allowed here because cd() stops following at them.
			if len(argv) > 2 || len(argv) == 2 && argv[1] != "-" && (strings.HasPrefix(argv[1], "-") || strings.HasPrefix(argv[1], "+")) {
				return false
			}
		}
	}
	return true
}

// vettedBuiltins are the names simple judges by the command word itself, so a variable that names
// one would get past it.
var vettedBuiltins = []string{"alias", "eval", "source", ".", "exec", "trap", "shopt", "declare", "typeset",
	"readonly", "local", "read", "mapfile", "readarray", "getopts", "set", "printf", "export", "cd",
	"pushd", "popd", "command", "builtin", "hash", "enable", "let", "function", "unset",
	// wrappers: the command after them is what runs
	"nice", "stdbuf", "ionice", "env", "xargs", "watch", "flock", "timeout", "nohup", "setsid", "noglob",
	"time", "sudo", "doas"}

// plainCommandVar reports whether a command word is exactly $NAME or ${NAME}, every assignment to
// NAME in the script is a literal program name, and none is a builtin simple vets by name (X=gh;
// $X …): the guard can then judge the command as that program.
func plainCommandVar(w string, sc script) bool {
	name, n := varRef(w)
	if name == "" || n != len(w) {
		return false
	}
	seen := false
	for _, sg := range sc.segs {
		for _, a := range sg.words {
			if v, ok := strings.CutPrefix(a, name+"="); ok {
				seen = true
				if v == "" || spliced(v) || strings.ContainsAny(v, " \t*?[") || slices.Contains(vettedBuiltins, filepath.Base(v)) {
					return false
				}
			}
		}
	}
	return seen
}

var braceRe = regexp.MustCompile(`\$\{[^}]*\}`)

var nameRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// safeSet allows only the set options that cannot change a path: -e, -u, -x, -v and -o pipefail
// (and their + forms), as in set -euo pipefail.
func safeSet(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) < 2 || (a[0] != '-' && a[0] != '+') || strings.Trim(a[1:], "euxvo") != "" {
			return false
		}
		if strings.Contains(a, "o") {
			if i++; i >= len(args) || !slices.Contains([]string{"pipefail", "errexit", "nounset", "xtrace"}, args[i]) || strings.Count(a, "o") > 1 {
				return false
			}
		}
	}
	return true
}

// subscriptRe finds an array subscript in a parameter expansion (${a[$i]}), which bash evaluates
// as arithmetic.
var subscriptRe = regexp.MustCompile(`\$\{[^}]*\[`)

// hiddenEval reports whether a script both hides a substitution from the parser (in single quotes,
// escaped in double quotes, or in a quoted here-document) and has a context that evaluates text
// again: arithmetic ((, $((, [[ -eq, let, declare -i, an array subscript), ${x@P} or PS4. There
// bash runs the hidden substitution (x='a[$(rm -rf ~)]'; echo $((x))), which the guard never sees.
func hiddenEval(raw string, sc script) bool {
	eval := strings.Contains(raw, "((") || strings.Contains(raw, "@P") || strings.Contains(raw, "PS4") || subscriptRe.MatchString(raw)
	for _, sg := range sc.segs {
		for _, w := range sg.words {
			eval = eval || slices.Contains([]string{"let", "[[", "declare", "typeset", "local", "readonly"}, w)
		}
	}
	if !eval {
		return false
	}
	for _, q := range []string{"<<'", "<<\"", "<<\\", "<<-'", "<<-\"", "<<-\\"} {
		if strings.Contains(raw, q) && (strings.Contains(raw, "$(") || strings.Contains(raw, "`")) {
			return true
		}
	}
	single, double := false, false
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		switch {
		case single:
			if ch == '\'' {
				single = false
			} else if ch == '`' || ch == '$' && i+1 < len(raw) && raw[i+1] == '(' {
				return true
			}
		case ch == '\\' && i+1 < len(raw):
			if n := raw[i+1]; n == '`' || n == '$' && i+2 < len(raw) && raw[i+2] == '(' {
				return true
			}
			i++
		case ch == '"':
			double = !double
		case ch == '\'' && !double:
			single = true
		}
	}
	return false
}

// dequote drops quotes and backslashes, as bash does before it reads a name.
func dequote(s string) string { return strings.NewReplacer("'", "", "\"", "", "\\", "").Replace(s) }

// newScope reads a script's raw text and parsed commands.
func newScope(raw string, sc script, parent *scope) scope {
	s := scope{spelled: map[string]int{}}
	if parent != nil {
		for k, v := range parent.spelled {
			s.spelled[k] += v
		}
		s.noExpand, s.harness, s.strict = parent.noExpand, parent.harness, parent.strict
	}
	s.strict = s.strict || !simple(raw, sc)
	raw = dequote(raw) // export "D"=/ and D''=/ assign D too
	for _, m := range nameRe.FindAllStringIndex(raw, -1) {
		i, j := m[0], m[1]
		if i > 0 {
			switch prev := raw[i-1]; {
			case isIdent(prev), prev == '$', prev == '-', prev == '/', prev == '.':
				continue // part of a longer word, $NAME, a flag or a path component: never assigns
			case prev == '{' && i > 1 && raw[i-2] == '$' && j < len(raw) && raw[j] == '}':
				continue // ${NAME}; ${NAME:=x} and the like can assign, so they count
			}
		}
		s.spelled[raw[i:j]]++
	}
	if strings.Contains(raw, "((") || s.spelled["IFS"] > 0 {
		s.noExpand = true
	}
	for _, sg := range sc.segs {
		w := leading(sg.words)
		if len(w) == 0 {
			continue
		}
		switch unmark(w[0]) {
		case "eval", "source", ".", "let":
			s.noExpand = true
		case "printf":
			// Only printf -v assigns (and simple refuses it); its other words are data.
			for _, a := range w[1:] {
				if strings.HasPrefix(a, "-v") || strings.HasPrefix(a, "-") && spliced(a) {
					s.noExpand = true
				}
			}
		case "declare", "typeset", "local", "readonly", "export", "read", "mapfile", "readarray", "getopts", "unset":
			for _, a := range w[1:] {
				name, _, _ := strings.Cut(a, "=")
				if strings.ContainsAny(name, "$`\x00[") {
					s.noExpand = true
				}
			}
		}
	}
	return s
}

func isIdent(b byte) bool {
	return b == '_' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9'
}

// keywords that lead a command; opens and closes change the nesting.
var (
	kwOpen  = []string{"if", "while", "until", "for", "select", "case", "{", "function"}
	kwClose = []string{"fi", "done", "esac", "}"}
	kwOther = []string{"then", "else", "elif", "do", "!", "time"}
)

// leading drops the keywords before a command's own words.
func leading(w []string) []string {
	for len(w) > 0 && (slices.Contains(kwOpen, w[0]) || slices.Contains(kwClose, w[0]) || slices.Contains(kwOther, w[0])) {
		w = w[1:]
	}
	return w
}

// nesting is how a command's leading keywords change the depth.
func nesting(w []string) (opens, closes int) {
	for _, a := range w {
		switch {
		case slices.Contains(kwOpen, a):
			opens++
		case slices.Contains(kwClose, a):
			closes++
		case slices.Contains(kwOther, a):
		default:
			return
		}
	}
	return
}

// cdUnfollowable reports a script whose cd the guard cannot place in order: a cd inside a loop, a
// branch or a group (a loop repeats it, so the commands before it run in its directory too), or a
// function next to any cd (the body runs where the call is). Every relative path is then unknowable
// from the start. Traps are judged after the script, against every directory it may reach.
func cdUnfollowable(sc script) bool {
	if !hasCd(sc) {
		return false
	}
	depth := 0
	for i, sg := range sc.segs {
		// name() { ...; }: the parser ends "name" at "(" and the body starts right after ")".
		if sg.end == "(" && i+1 < len(sc.segs) && sc.segs[i+1].sep == ")" {
			return true
		}
		opens, closes := nesting(sg.words)
		if slices.Contains(sg.words[:opens+closes], "function") {
			return true
		}
		if w := stripWrappers(leading(sg.words)); depth+opens > 0 && len(w) > 0 &&
			slices.Contains([]string{"cd", "pushd", "popd"}, filepath.Base(unmark(w[0]))) {
			return true
		}
		depth = max(depth+opens-closes, 0)
	}
	return false
}

// definesHarness reports a script that defines a function or alias named loop-harness, which would
// run in place of the broker with the agent's own variables.
func definesHarness(sc script) bool {
	for i, sg := range sc.segs {
		w := sg.words
		if len(w) > 0 && w[len(w)-1] == "loop-harness" && sg.end == "(" && i+1 < len(sc.segs) && sc.segs[i+1].sep == ")" {
			return true
		}
		for j, a := range w {
			if a == "function" && j+1 < len(w) && strings.HasPrefix(w[j+1], "loop-harness") ||
				j > 0 && w[0] == "alias" && strings.HasPrefix(a, "loop-harness=") {
				return true
			}
		}
	}
	return false
}

func hasCd(sc script) bool {
	for _, sg := range sc.segs {
		if w := stripWrappers(leading(sg.words)); len(w) > 0 && slices.Contains([]string{"cd", "pushd", "popd"}, filepath.Base(unmark(w[0]))) {
			return true
		}
	}
	return false
}

// varRef reads $NAME or ${NAME} at the start of s: the name and its length, or "" for anything
// else ($1, $!, ${x:-y}, a lone $).
func varRef(s string) (string, int) {
	if strings.HasPrefix(s, "${") {
		end := strings.IndexByte(s, '}')
		if end < 0 {
			return "", 0
		}
		if n := s[2:end]; nameRe.FindString(n) == n && n != "" {
			return n, end + 1
		}
		return "", 0
	}
	n := nameRe.FindString(s[1:])
	if n == "" || !strings.HasPrefix(s[1:], n) {
		return "", 0
	}
	return n, len(n) + 1
}

// lookup is every value a variable can have here, or false when the guard cannot know it.
func (c *Config) lookup(name string, st *shellState) ([]string, bool) {
	if st.sc.noExpand || st.sc.strict {
		return nil, false
	}
	if v, ok := st.vars[name]; ok {
		return v, true
	}
	if st.sc.spelled[name] > 0 {
		return nil, false // the script sets it some way the guard does not follow, or later
	}
	switch name {
	case "HOME":
		if c.Home != "" {
			return []string{c.Home}, true
		}
	case "TMPDIR":
		return []string{tmpRoot}, true
	case "PWD":
		if !st.moved {
			return slices.Clone(st.dirs), true
		}
	}
	if st.sc.harness {
		if v := c.Vars[name]; v != "" {
			return []string{v}, true
		}
	}
	return nil, false
}

// expand is every value raw word w can have after variable and ~ expansion, or false when one of
// its variables (or a command substitution) is unknown.
func (c *Config) expand(w string, st *shellState) ([]string, bool) {
	if strings.ContainsAny(w, "\x00`") {
		return nil, false
	}
	if strings.HasPrefix(w, "~") {
		// Only ~ and ~/ are $HOME; ~-, ~+ and ~user are other directories.
		if w != "~" && !strings.HasPrefix(w, "~/") || st.sc.noExpand || st.sc.spelled["HOME"] > 0 || c.Home == "" {
			return nil, false
		}
		w = c.Home + w[1:]
	}
	outs := []string{""}
	for i := 0; i < len(w); {
		j := strings.IndexByte(w[i:], '$')
		if j != 0 {
			if j < 0 {
				j = len(w) - i
			}
			for k := range outs {
				outs[k] += w[i : i+j]
			}
			i += j
			continue
		}
		name, n := varRef(w[i:])
		if name == "" {
			return nil, false
		}
		vals, ok := c.lookup(name, st)
		if !ok {
			return nil, false
		}
		for _, v := range vals {
			// Unquoted, the shell splits a value on whitespace and globs it: not one path.
			if strings.ContainsAny(v, " \t\n*?[") {
				return nil, false
			}
		}
		var next []string
		for _, o := range outs {
			for _, v := range vals {
				next = append(next, o+v)
			}
		}
		if len(next) > maxValues {
			return nil, false
		}
		outs, i = next, i+n
	}
	return outs, true
}

// assign records the assignments of a command that always runs in this shell.
func (c *Config) assign(sg segment, depth int, subs []string, st *shellState) {
	w := sg.words
	if len(w) > 0 && w[0] == "export" {
		w = w[1:]
	}
	plain := depth == 0 && sg.paren == 0 && slices.Contains([]string{"", ";", "\n", "&"}, sg.sep) &&
		sg.end != "|" && sg.end != "&" && len(w) > 0
	for _, a := range w {
		plain = plain && isAssignment(a)
	}
	if !plain || st.sc.strict {
		return
	}
	for _, a := range w {
		name, val, _ := strings.Cut(a, "=")
		if st.sc.spelled[name] != 1 {
			continue // set elsewhere too
		}
		delete(st.vars, name)
		delete(st.bg, name)
		switch n, ok := marked(val); {
		case val == "$!":
			st.bg[name] = true
		case ok && n < len(subs) && strings.Join(strings.Fields(subs[n]), " ") == "mktemp -d":
			if _, known := c.lookup("TMPDIR", st); known {
				st.vars[name] = []string{mktempDir}
			}
		default:
			if vals, ok := c.expand(val, st); ok {
				st.vars[name] = vals
			}
		}
	}
}

// next sets the directories the command sg runs in.
func (st *shellState) next(sg segment) {
	switch sg.sep {
	case "", ";", "\n", "&", "(":
		st.orSeen = false // a new and-or list
	case "||":
		st.orSeen = true
	}
	if sg.sep != "&&" || sg.paren != st.chainParen {
		st.chain = nil
	}
	st.dirs = st.all
	if st.chain != nil {
		st.dirs = st.chain
	}
}

// cd follows a cd or pushd (popd and anything it cannot resolve: moved). andThen: the next
// command runs only if this cd ran in this shell and succeeded (`cd X && ...` with no || before it
// in the list, no pipe, no !, no wrapper): only then are the old directories dropped for it.
func (c *Config) cd(name string, args []string, andThen bool, paren int, st *shellState) {
	if name == "popd" {
		st.moved = true
		return
	}
	for len(args) > 0 && slices.Contains([]string{"-L", "-P", "-e", "-@", "--"}, args[0]) {
		args = args[1:]
	}
	if len(args) == 0 && name == "cd" {
		args = []string{c.Home}
	}
	if len(args) != 1 || strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[0], "+") {
		st.moved = true
		return
	}
	vals, ok := c.expand(args[0], st)
	if !ok || st.sc.strict && !(len(vals) == 1 && filepath.IsAbs(vals[0])) {
		st.moved = true // strict: only a literal absolute cd is followed, as before
		return
	}
	if st.sc.strict {
		andThen = false
	}
	var add []string
	for _, v := range vals {
		if v == "" || strings.ContainsAny(v, "*?[{") {
			st.moved = true
			return
		}
		bases := []string{""}
		if !filepath.IsAbs(v) {
			// CDPATH would send a bare name elsewhere.
			if !strings.HasPrefix(v, "./") && !strings.HasPrefix(v, "../") && v != "." && v != ".." &&
				(os.Getenv("CDPATH") != "" || st.sc.spelled["CDPATH"] > 0) {
				st.moved = true
				return
			}
			bases = st.dirs
		}
		for _, b := range bases {
			p := filepath.Join(b, v)
			// The shell's logical path, and where the symlinks really lead (cd -P, or -L's fallback).
			add = append(add, filepath.Clean(p))
			if r, err := filepath.EvalSymlinks(p); err == nil {
				add = append(add, r)
			}
		}
	}
	for _, d := range add {
		if !slices.Contains(st.all, d) {
			st.all = append(st.all, d)
		}
	}
	if len(st.all) > maxDirs {
		st.moved = true
	}
	for _, d := range add {
		if strings.HasPrefix(d, tmpRoot) {
			andThen = false // if TMPDIR is unset, cd $TMPDIR goes home or nowhere
		}
	}
	if andThen && !st.moved && len(add) > 0 {
		st.chain, st.chainParen = add, paren
	}
}

// display is p as the agent wrote it, for a refusal.
func display(p string) string {
	return strings.ReplaceAll(strings.ReplaceAll(p, mktempDir, "$(mktemp -d)"), tmpRoot, "$TMPDIR")
}

// inTmp reports whether p is strictly inside $TMPDIR.
func inTmp(p string) bool { return strings.HasPrefix(p, tmpRoot+"/") }

// ---- kill ----

const killHow = "kill only a process your own command started: `cmd & P=$!; ...; kill $P` (or kill $!, kill %1), or the pid of a process this run started; pkill and killall match by name and stay refused"

// killOK reports whether a kill signals only processes this run started: $! or a variable set to it,
// a job of this shell (%1), or pids that are descendants of the run's claude process.
func (c *Config) killOK(args, subs []string, st *shellState) bool {
	if len(args) == 0 {
		return false
	}
	if args[0] == "-l" || args[0] == "-L" {
		return true
	}
	switch {
	case args[0] == "-s" || args[0] == "-n":
		if len(args) < 2 {
			return false
		}
		args = args[2:]
	case strings.HasPrefix(args[0], "-") && args[0] != "--":
		args = args[1:]
	}
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return false
	}
	for _, a := range args {
		if !c.ownPid(a, subs, st) {
			return false
		}
	}
	return true
}

var jobRe = regexp.MustCompile(`^%([0-9]+|%|\+|-)$`)

func (c *Config) ownPid(a string, subs []string, st *shellState) bool {
	if jobRe.MatchString(a) || a == "$!" {
		return true
	}
	if name, n := varRef(a); name != "" && n == len(a) && st.bg[name] && !st.sc.noExpand {
		return true
	}
	if pidRe.MatchString(a) {
		pid, err := strconv.Atoi(a)
		return err == nil && c.descendant(pid)
	}
	if pid, ok := c.pidFromFile(a, subs, st); ok {
		return c.descendant(pid)
	}
	return false
}

// pidFromFile reads $(cat <file>) when the file holds exactly one pid now (killZero's rule).
func (c *Config) pidFromFile(a string, subs []string, st *shellState) (int, bool) {
	n, ok := marked(a)
	if !ok || n >= len(subs) {
		return 0, false
	}
	segs, inner, err := parseRaw(subs[n])
	if err != nil || len(inner) > 0 || len(segs) != 1 || len(segs[0]) != 2 || segs[0][0] != "cat" {
		return 0, false
	}
	file := segs[0][1]
	if strings.ContainsAny(file, "$`*?[") || (st.moved && !filepath.IsAbs(c.expandHome(file))) {
		return 0, false
	}
	pid := 0
	for _, dir := range st.dirs {
		if c.checkRead(file, dir).Deny {
			return 0, false
		}
		b, err := readSmall(c.resolve(file, dir), 64)
		if err != nil || !pidRe.MatchString(strings.TrimSpace(string(b))) {
			return 0, false
		}
		p, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if pid != 0 && p != pid {
			return 0, false
		}
		pid = p
	}
	return pid, pid > 0
}

// descendant reports whether pid is a process under the run's claude process (Linux /proc; on
// other systems the guard cannot tell, and refuses).
func (c *Config) descendant(pid int) bool {
	if c.runRoot <= 1 || pid <= 1 || pid == c.runRoot {
		return false
	}
	for i, p := 0, pid; i < 256; i++ {
		pp, ok := ppid(p)
		if !ok || pp <= 1 {
			return false
		}
		if pp == c.runRoot {
			return true
		}
		p = pp
	}
	return false
}

func ppid(pid int) (int, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	// pid (comm) state ppid ...: comm may hold spaces and parens, so read after the last ")".
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 2 {
		return 0, false
	}
	p, err := strconv.Atoi(f[1])
	return p, err == nil
}

// findRunRoot is the topmost ancestor of pid (pid included) whose environment names this guard
// config: the claude process the runner started with LOOP_GUARD_CONFIG set. 0 when there is none.
func findRunRoot(configPath string, pid int) int {
	want := []byte(ConfigEnv + "=" + configPath + "\x00")
	root := 0
	for i := 0; i < 256 && pid > 1; i++ {
		if env, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ"); err == nil &&
			(strings.HasPrefix(string(env), string(want)) || strings.Contains(string(env), "\x00"+string(want))) {
			root = pid
		}
		p, ok := ppid(pid)
		if !ok {
			break
		}
		pid = p
	}
	return root
}

// ---- git worktree ----

var shaRe = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// detachedRef reports a commit-ish git worktree add checks out detached: not a local branch name.
func detachedRef(r string) bool {
	return strings.HasPrefix(r, "origin/") || strings.HasPrefix(r, "refs/remotes/") || strings.HasPrefix(r, "refs/tags/") ||
		r == "HEAD" || r == "@" || strings.HasPrefix(r, "HEAD~") || strings.HasPrefix(r, "HEAD^") || shaRe.MatchString(r)
}

const worktreeHow = "from inside this worktree, `git worktree add --detach <dir> <commit>` and `git worktree remove [--force] <dir>` work for a <dir> under .loop/scratch/ or $TMPDIR; the other worktree commands are the runner's (it prunes after the run). Or extract a tree: `git archive <commit> | tar -x -C .loop/scratch/<dir>`"

// checkWorktree allows a detached worktree of the run's own repo inside the run's own area.
func (c *Config) checkWorktree(rest []string, gitDirs []string, ok bool, target string, st *shellState) Decision {
	refuse := func(why string) Decision { return deny(RuleGitWorktree, target, why+"; "+worktreeHow) }
	if len(rest) == 0 || rest[0] == "list" {
		return Decision{}
	}
	sub := rest[0]
	if sub != "add" && sub != "remove" {
		return refuse("git worktree " + sub + " is the runner's")
	}
	wt := realRoot(c.Worktree)
	for _, v := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR"} {
		if st.sc.spelled[v] > 0 || os.Getenv(v) != "" {
			ok = false
		}
	}
	if !ok {
		return refuse("the guard cannot tell which repository this git runs in (no -C to an unknown dir, --git-dir, GIT_DIR, GIT_WORK_TREE or GIT_COMMON_DIR)")
	}
	for _, d := range gitDirs {
		if !within(c.resolve(d, ""), wt) {
			return refuse("only the run's own repository (run it from inside this worktree)")
		}
	}
	detach := false
	var paths []string
	for _, a := range rest[1:] {
		switch {
		case a == "--detach" || a == "-d":
			detach = true
		case slices.Contains([]string{"-q", "--quiet", "-f", "--force", "--no-checkout", "--checkout"}, a):
		case strings.HasPrefix(a, "-"):
			return refuse("git worktree " + sub + " " + a + " is not allowed")
		default:
			paths = append(paths, a)
		}
	}
	// Without --detach git checks out a local branch named so (holding it in the shared mirror), or
	// makes one after the directory; a remote-tracking ref, HEAD or a sha it checks out detached.
	if sub == "add" && !detach && (len(paths) != 2 || !detachedRef(paths[1])) {
		return refuse("a worktree on a branch would hold that branch in the shared mirror: add --detach")
	}
	if len(paths) == 0 || sub == "remove" && len(paths) != 1 || len(paths) > 2 {
		return refuse("git worktree " + sub + " needs its directory")
	}
	vals, known := c.expand(paths[0], st)
	if !known {
		return refuse("the directory " + paths[0] + " cannot be resolved")
	}
	for _, v := range vals {
		for _, d := range gitDirs {
			p := c.resolve(v, d)
			// remove only a dir this command made in $TMPDIR, which other sessions share.
			inTmpOK := inTmp(p) && (sub == "add" || within(p, mktempDir))
			inside := inTmpOK || p != wt && within(p, wt) && c.denyWriteRel(p) == "" ||
				p != realRoot(c.Scratch) && within(p, realRoot(c.Scratch))
			if !inside {
				return refuse("the directory " + display(p) + " is not inside this run's worktree (outside its protected paths), scratch dir or $TMPDIR")
			}
		}
	}
	return Decision{}
}

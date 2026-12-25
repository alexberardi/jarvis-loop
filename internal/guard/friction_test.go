package guard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The guard follows cd and the variables it can know, lets a run make detached worktrees in its own
// area and kill what it started (docs/decisions/2026-12-24-guard-follows-cd-and-vars.md). The
// "allowed" rows are commands it refused in live runs (2026-12-22..24, paths moved to the fixture);
// the "refused" rows are the dangerous variants, which stay refused.
func TestGuardFriction(t *testing.T) {
	f := newFixture(t)
	other := filepath.Join(f.work, "13-build") // another run's worktree
	if err := os.MkdirAll(filepath.Join(other, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.cfg.Vars = map[string]string{"LOOP_WORKTREE": f.wt, "LOOP_EVIDENCE_DIR": filepath.Join(f.wt, ".loop", "evidence"),
		"LOOP_SANDBOX": "loop-12", "LOOP_HARNESS_DIR": f.wt}
	wt := f.wt
	cases := []struct {
		name, cmd, rule string
	}{
		// write_protected "a write to a relative path after cd cannot be checked" (86 in 3 days).
		{"cd to the worktree, then relative writes", "cd " + wt + "; mkdir -p .loop/evidence; tail -6 .loop/scratch/vitest.log > .loop/evidence/vitest.txt", ""},
		{"cd $TMPDIR, clone there", "cd $TMPDIR && mkdir -p ns && cd ns && git clone -q --depth 1 https://github.com/alexberardi/jarvis-node-setup.git 2>&1 | tail -2; cd jarvis-node-setup 2>/dev/null && grep -rn presets --include=*.py . | head -15", ""},
		{"relative cd down and back up", "cd " + wt + "/web/admin; npx vitest run > ../../.loop/scratch/vt.log 2>&1; grep -E 'FAIL' ../../.loop/scratch/vt.log; cd ../..; GOTMPDIR=$PWD/.loop/scratch scripts/check > .loop/scratch/check.log 2>&1; echo check $?", ""},
		{"cd into a checkout, write evidence above it", "cd " + wt + "; mkdir -p .loop/evidence; cd repos/alexberardi-jarvis-loop; { echo '# code read'; sed -n 549,560p x.go; } > ../../.loop/evidence/code.md", ""},
		{"archive main into scratch and test there", "cd " + wt + "; mkdir -p .loop/scratch/base && git archive origin/main | tar -x -C .loop/scratch/base && cd .loop/scratch/base && GOTMPDIR=$PWD/.. go test ./internal/runner/ > ../gotest-base.log 2>&1; echo $?", ""},
		{"a variable set once, a function that cds", "W=" + wt + "; S=$W/.loop/scratch; export GOTMPDIR=$S; L=$W/.loop/evidence/revert-checks.log; : > $L\nrun(){ echo \"== $1\" >> $L; (cd $W && go test $2 -run \"$3\" -count=1 2>&1 | head -5) >> $L; }\nrun a ./internal/store", ""},
		{"cd .loop && relative redirect", "cd .loop && { echo '# Test log'; ../.venv/bin/python -m pytest -q 2>&1 | tail -1; } > evidence/test.md", ""},
		// unparseable "<< next to (( arithmetic" on quoted here-documents (#151).
		{"python3 quoted heredoc with (( in it", "python3 - <<'E'\nprint(len((1,2)))\nE", ""},
		{"cat quoted heredoc JSON with ((", "cat > .loop/scratch/result.json <<'EOF'\n{\"s\": \"f((x))\"}\nEOF", ""},
		{"rm after a shift in (( ))", "(( x = 1 <<'E' ))\n((\nE\nrm -rf /x", RuleUnparseable},
		{"loop with no cd in it", "cd .loop/scratch/rec && E=../../evidence && mkdir -p $E && for f in *.mp4; do ffprobe -v error \"$f\"; done | tee $E/ffprobe.txt", ""},

		// rm_outside "rm -r with an unexpanded variable" (27).
		{"rm a variable set once", "cd " + wt + "; export GOTMPDIR=$PWD/.loop/scratch; m=.loop/scratch/main; rm -rf $m; mkdir -p $m; git archive origin/main | tar -x -C $m; cd $m; go test ./internal/runner -count=1", ""},
		{"rm in a mktemp dir after cd", "T=$(mktemp -d) && cd $T && rm -rf em && git clone -q --depth 1 https://github.com/alexberardi/jarvis-cmd-email em 2>&1 | tail -2", ""},
		{"rm a mktemp dir", "T=$(mktemp -d); nf=$T/nf; mkdir -p $nf; ln -s /bin/sh $nf/sh; rm -rf $T", ""},
		{"rm $PWD-based paths", "S=$PWD/.loop/scratch && rm -rf $S/ready $S/stop $S/vid && go test ./internal/web > $S/server.log 2>&1", ""},
		{"rm a scratch dir set after a substitution", "T=$(git merge-tree --write-tree origin/main HEAD); D=.loop/scratch/merged; rm -rf $D; mkdir -p $D; git archive $T | tar -x -C $D", ""},
		{"rm $LOOP_EVIDENCE_DIR under loop-harness run", "loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR/e2e-mobile && scripts/e2e mobile --name \"$LOOP_SANDBOX\" --mobile-repo \"$LOOP_WORKTREE\"'", ""},

		// git_worktree "worktrees are created and removed by the runner" (22).
		{"detached worktree in scratch", "cd " + wt + "; git worktree add -q --detach .loop/scratch/main origin/main 2>&1 | tail -1; cd .loop/scratch/main && go test ./internal/runner", ""},
		{"detached worktree in $TMPDIR", "export GOTMPDIR=$PWD/.loop/scratch; W=$TMPDIR/main-wt; git worktree add -q --detach $W origin/main 2>&1 | tail -2; cd $W && go test -count=1 ./internal/runner/", ""},
		{"worktree of a remote-tracking ref (git detaches)", "export GOTMPDIR=$PWD/.loop/scratch; git worktree add -q .loop/scratch/main origin/main 2>&1|tail -1; cd .loop/scratch/main && go test ./internal/runner", ""},
		{"cd in and back out with &&", "cd .loop/scratch/main && go test ./... > ../t.log; cd " + wt + " && cd .loop/scratch/main && cd ../../.. && git worktree remove --force .loop/scratch/main", ""},
		{"remove it again", "git worktree remove --force .loop/scratch/main", ""},
		{"list", "git worktree list", ""},
		{"cd, then a here-document", "cd internal && cat > ../.loop/result.json <<'EOF'\n{\"outcome\": \"ready_for_pr\"}\nEOF\n", ""},
		{"a here-document with arrays and PATH in its body", "cd internal && python3 - <<'EOF' > ../.loop/scratch/o.txt\nt=(1, 2)\nprint(os.environ['PATH'])\nEOF", ""},
		{"set -euo pipefail, then cd", "set -euo pipefail; cd internal && echo x > ../.loop/scratch/o.txt", ""},
		{"arithmetic on a substitution's output", "n=$(wc -l < go.mod); echo $((n+1)) > .loop/scratch/n.txt", ""},
		{"bash -c with a literal script", "bash -c 'cd internal && go vet ./...'", ""},
		{"diff of two process substitutions", "diff <(sort a) <(sort b) > .loop/scratch/d.txt", ""},
		{"bash reading a quoted here-document", "bash <<'EOF'\ncd internal && go vet ./...\nEOF", ""},
		{"a venv python through a variable", "VENV=.venv; \"$VENV/bin/python\" -m pytest -q > .loop/scratch/py.log", ""},
		{"a tool under an unknown dir", "\"$GOBIN/golangci-lint\" run ./...", ""},
		{"bash -c with a plain script", "bash -c 'echo hi'", ""},
		{"a command in a known variable", "G=git; $G status --short", ""},
		{"printf %d of a literal and a known number", "count=3; printf '%d %s\\n' $count x > .loop/scratch/n.txt", ""},
		{"a whole array", "echo \"${a[@]}\" ${BASH_REMATCH[1]}", ""},
		{"command -v of a loop variable", "T=$(mktemp -d); for c in mkdir rm; do ln -s \"$(command -v $c)\" $T/$c; done", ""},
		{"bash -lc with a plain script", "bash -lc 'go vet ./...'", ""},
		{"printf with a known %s format", "F=%s; printf $F x > .loop/scratch/f.txt", ""},
		{"printf of a literal format holding \"$@\"", "printf '#!/bin/sh\\nexec python3 \"$@\"\\n' > .loop/scratch/py", ""},
		{"timeout before a test", "timeout 60 go test ./... > .loop/scratch/t.log 2>&1", ""},
		{"timeout with --preserve-status and -k", "timeout --preserve-status -k 5 60 go test ./...", ""},
		{"nice -n before a test", "nice -n 10 go test ./...", ""},
		{"env with an assignment", "env GOFLAGS=-count=1 go test ./...", ""},
		{"env -u", "env -u GOFLAGS go test ./...", ""},
		{"time -p a test", "time -p go test ./...", ""},
		{"stdbuf -oL a test", "stdbuf -oL go test ./... | tee .loop/scratch/t.log", ""},
		{"xargs -0 -n1 grep", "find . -name '*.go' -print0 | xargs -0 -n1 grep -l TODO", ""},
		{"flock around a test", "flock .loop/scratch/lock go test ./...", ""},
		{"watch a test", "watch -n 5 'go test ./internal/guard'", ""},
		{"watch -d -x a test", "watch -d -x go test ./internal/guard", ""},
		{"watch -x a test", "watch -x go test ./internal/guard", ""},
		{"find -delete in scratch", "find .loop/scratch -name '*.log' -delete", ""},
		{"git clean -fd", "git clean -fd", ""},

		// denied_command kill (8): what the command itself started.
		{"kill $! through a variable", "python3 -m http.server -b 127.0.0.1 8769 >/dev/null 2>&1 & P=$!; curl -s 127.0.0.1:8769/; kill $P", ""},
		{"kill $!", "go run ./cmd/x & sleep 1; kill -TERM $!", ""},
		{"kill a job", "sleep 300 & kill %1", ""},

		// Still refused: writes into protected places through the cd and variables now followed.
		{"cd into .git", "cd .git && touch config", RuleWriteProtected},
		{"cd into .git/hooks", "cd .git/hooks; echo x > pre-commit", RuleWriteProtected},
		{"cd $PWD/.claude", "cd $PWD/.claude && echo x > settings.json", RuleWriteProtected},
		{"a variable naming .git", "D=.git; cd $D; touch config", RuleWriteProtected},
		{"through a symlink", "cd inner/../.git && touch hooks/x", RuleWriteProtected},
		{"&& after a subshell's cd", "(cd .git && true) && touch config", RuleWriteProtected},
		{"; after a cd that may fail", "cd internal && true; echo x > .git/config", RuleWriteProtected},
		{"cd in a loop", "for d in a b; do cd ..; done; touch .git-ish", RuleWriteProtected},
		{"cd in a branch", "if true; then cd sub; fi; touch x", RuleWriteProtected},
		{"cd to an unknown variable", "cd $SOMEDIR && touch x", RuleWriteProtected},
		{"cd -", "cd " + wt + "/internal; cd -; touch x", RuleWriteProtected},
		{"a function and a cd", "f(){ touch config; }; cd .git; f", RuleWriteProtected},
		{"eval then a relative write", "eval cd .git; touch config", RuleWriteProtected},
		{"cd ~ after HOME is reset", "HOME=" + wt + "; cd ~/.git && touch config", RuleWriteProtected},
		{"rm ~ after HOME is reset", "HOME=" + wt + "/.loop/scratch; rm -rf ~/x", RuleRmOutside},
		{"write via $TMPDIR set to the worktree", "TMPDIR=" + wt + "; echo x > $TMPDIR/.git/config", RuleWriteProtected},

		// Still refused: rm -r outside the run's area, unknown or user-controlled variables.
		{"rm $HOME", "rm -rf $HOME", RuleRmOutside},
		{"cd $HOME, rm", "cd $HOME && rm -rf x", RuleRmOutside},
		{"cd ~/.config, rm", "cd ~/.config && rm -rf jarvis-loop", RuleRmOutside},
		{"rm the loop's config", "rm -rf ~/.config/jarvis-loop", RuleProtectedPath},
		{"rm another run's worktree", "rm -rf " + other + "/src", RuleRmOutside},
		{"cd to another run's worktree, rm", "cd " + other + " && rm -rf src", RuleRmOutside},
		{"rm / via a variable", "X=/; rm -rf $X", RuleRmOutside},
		{"rm / via an empty variable", "X=; rm -rf $X/", RuleRmOutside},
		{"rm via an unknown variable", "rm -rf $FOO/x", RuleRmOutside},
		{"rm $LOOP_EVIDENCE_DIR in the agent's own shell (unset there)", "rm -rf $LOOP_EVIDENCE_DIR/e2e-mobile", RuleRmOutside},
		{"rm a conditional variable", "false && D=.loop/scratch; rm -rf $D/", RuleRmOutside},
		{"rm a variable set in a branch", "if x; then D=.loop/x; fi; rm -rf $D/*", RuleRmOutside},
		{"rm a variable set twice", "D=.loop/x; D=/; rm -rf $D", RuleRmOutside},
		{"rm a variable set in a pipeline", "D=.loop/x | true; rm -rf $D/", RuleRmOutside},
		{"rm $TMPDIR the script reset", "TMPDIR=/home; rm -rf $TMPDIR/x", RuleRmOutside},
		{"rm $TMPDIR exported elsewhere", "export TMPDIR=$HOME; rm -rf $TMPDIR/x", RuleRmOutside},
		{"rm a variable eval set", "eval \"X=/\"; rm -rf $X/y", RuleRmOutside},
		{"rm through arithmetic", "n=X; (( $n = 1 )); rm -rf $X/y", RuleUnparseable},
		{"rm $TMPDIR itself", "rm -rf $TMPDIR", RuleRmOutside},
		{"rm everything in $TMPDIR", "rm -rf \"$TMPDIR\"/*", RuleRmOutside},
		{"rm above $TMPDIR", "rm -rf $TMPDIR/../..", RuleRmOutside},
		{"rm ${VAR:-default}", "rm -rf ${D:-/}", RuleRmOutside},
		{"rm in a loop's cd", "for d in a b; do cd ..; done; rm -rf x", RuleRmOutside},

		// $TMPDIR is shared by every Claude session on the box: only a dir this command made.
		{"rm in $TMPDIR after cd", "cd $TMPDIR && rm -rf em", RuleRmOutside},
		{"rm $TMPDIR/dir", "b=$TMPDIR/base73; rm -rf $b", RuleRmOutside},
		{"rm another session's dir in $TMPDIR", "rm -rf $TMPDIR/s/123", RuleRmOutside},
		{"worktree remove in $TMPDIR", "git worktree remove --force $TMPDIR/main-wt", RuleGitWorktree},
		// rm of the worktree's protected paths, or of what holds them.
		{"rm -rf .git", "rm -rf .git", RuleRmOutside},
		{"rm -rf .claude", "rm -rf .claude", RuleRmOutside},
		{"rm -rf a trusted dir's parent", "rm -rf scripts", RuleRmOutside},
		{"rm -rf the worktree", "rm -rf " + wt, RuleRmOutside},
		{"rm -rf .", "rm -rf .", RuleRmOutside},
		{"rm a protected file", "rm -f .claude/settings.json", RuleWriteProtected},

		// Review of #207: && after a cd that never ran, ran in a subshell, under ! or a wrapper.
		{"|| then cd then &&", "true || cd /tmp && echo x > .claude/settings.json", RuleWriteProtected},
		{"cd in, || cd out, &&", "cd .claude; true || cd /tmp && echo x > settings.json", RuleWriteProtected},
		{"pipeline cd", "true | cd /tmp && echo x > .claude/settings.json", RuleWriteProtected},
		{"! cd", "! cd /nonexistent && echo x > .claude/settings.json", RuleWriteProtected},
		{"|| cd, write .git", "true || cd /tmp && echo 'gitdir: /x' > .git", RuleWriteProtected},
		{"pipeline cd, trusted file", "true | cd /tmp && echo x > scripts/sandbox", RuleWriteProtected},
		{"nohup cd", "nohup cd /tmp && echo x > .claude/settings.json", RuleWriteProtected},
		{"env cd", "env cd /tmp && echo x > .claude/settings.json", RuleWriteProtected},
		{"|| cd, rm elsewhere", "cd " + other + "; true || cd " + wt + " && rm -rf src", RuleRmOutside},
		{"! cd, worktree elsewhere", "cd " + other + "; ! cd " + wt + " && git worktree add --detach .loop/scratch/x HEAD", RuleGitWorktree},
		// ~-, ~+ and ~user are not $HOME.
		{"cd ~-", "cd .claude && cd /tmp && cd ~- && echo x > settings.json", RuleWriteProtected},
		{"cd ~+", "cd .claude; cd ~+ && echo x > settings.json", RuleWriteProtected},
		{"cd ~user", "cd ~nobody/w && echo x > .claude/settings.json", RuleWriteProtected},
		{"rm ~user", "rm -rf ~nobody/x", RuleRmOutside},
		// Word splitting and IFS.
		{"value with a space", "D=\"x $HOME/.android\"; rm -rf $D", RuleRmOutside},
		{"value with a space under loop-harness run", "loop-harness run 'D=\"x $HOME/.android\"; rm -rf $D'", RuleRmOutside},
		{"value with a glob", "D='.loop/*'; rm -rf $D", RuleRmOutside},
		{"IFS", "IFS=q; D=q" + other + "; rm -rf $D", RuleRmOutside},
		// A function or alias named loop-harness, or another loop-harness binary.
		{"function loop-harness", "loop-harness(){ eval \"$2\"; }; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR/x'", RuleNever},
		{"function keyword loop-harness", "function loop-harness { eval \"$2\"; }; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR/x'", RuleNever},
		{"alias loop-harness", "alias loop-harness='bash -c'; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR/x'", RuleNever},
		{"a loop-harness by path", "./loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR/x'", RuleRmOutside},
		{"eval before loop-harness", "eval x=1; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR/x'", RuleRmOutside},
		// git's environment points it at another repository.
		{"GIT_DIR", "GIT_DIR=" + other + "/.git git worktree add --detach .loop/scratch/m HEAD", RuleGitWorktree},
		{"export GIT_WORK_TREE", "export GIT_WORK_TREE=" + other + "; git worktree add --detach .loop/scratch/m HEAD", RuleGitWorktree},
		{"GIT_COMMON_DIR", "GIT_COMMON_DIR=" + other + "/.git git worktree remove .loop/scratch/m", RuleGitWorktree},

		// Review round 2: newlines, |&, arrays, look-alike mktemp, PATH and hash (the allowlist).
		{"|| then newline", "true ||\ncd /tmp && echo x > .claude/settings.json", RuleWriteProtected},
		{"|| comment newline", "true || # c\ncd /tmp && echo x > .claude/settings.json", RuleWriteProtected},
		{"| then newline", "true |\ncd /tmp && echo x > .claude/settings.json", RuleWriteProtected},
		{"|& cd", "true |& cd /tmp && echo x > .claude/settings.json", RuleWriteProtected},
		{"cd in, |& cd out", "cd .claude; true |& cd /tmp && echo x > settings.json", RuleWriteProtected},
		{"here-document opener ending in ||", "cat <<E ||\nx\nE\ncd /tmp && echo x > .claude/settings.json", RuleWriteProtected},
		{"commands after a here-document", "true || cat <<E\nx\nE\ncd /tmp && echo x > .claude/settings.json", RuleWriteProtected},
		{"backslash continuation", "true || \\\ncd /tmp && echo x > .claude/settings.json", RuleWriteProtected},
		{"array assignment", "D=(/ x); rm -rf ${D}" + strings.TrimPrefix(f.home, "/") + "/.android", RuleRmOutside},
		{"array of /", "D=(/); rm -rf ${D}tmp/x", RuleRmOutside},
		{"mktemp function", "mktemp(){ echo .claude; }; T=$(mktemp -d); rm -rf $T", RuleRmOutside},
		{"mktemp via PATH", "PATH=.loop/scratch:$PATH; T=$(mktemp -d); rm -rf $T", RuleRmOutside},
		{"loop-harness via PATH prefix", "PATH=.loop/scratch:$PATH loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleRmOutside},
		{"loop-harness via export PATH", "export PATH=.loop/scratch:$PATH; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleRmOutside},
		{"loop-harness via hash", "hash -p .loop/scratch/x loop-harness; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleRmOutside},
		// command with flags, rm options in variables, removals not through rm, ANSI-C quoting.
		{"command -p cd", "command -p cd .claude; echo x > settings.json", RuleWriteProtected},
		{"command -- cd", "command -- cd .claude; echo x > settings.json", RuleWriteProtected},
		{"rm flags in a variable", "F=-rf; rm $F " + f.home + "/.android", RuleRmOutside},
		{"rm flags in a variable under loop-harness run", "loop-harness run 'F=-rf; rm $F ~/.android'", RuleRmOutside},
		{"rm -$F", "rm -$F ~/.android", RuleRmOutside},
		{"find -delete on .claude", "find .claude -delete", RuleRmOutside},
		{"find -exec rm outside", "find " + other + " -name x -exec rm {} +", RuleRmOutside},
		{"xargs rm", "echo .claude | xargs rm -rf", RuleRmOutside},
		{"git clean -fdx", "git clean -fdx", RuleRmOutside},
		{"git clean -X", "git clean -f -X", RuleRmOutside},
		{"unlink .git", "unlink .git", RuleWriteProtected},
		{"mv .claude away", "mv .claude x", RuleWriteProtected},
		{"ANSI-C write target", "echo x > $'\\x2eclaude/settings.json'", RuleWriteProtected},
		{"ANSI-C after cd", "cd $'\\x2eclaude' && echo x > settings.json", RuleWriteProtected},

		// Review round 3: names hidden by quotes, shell options, traps, here-documents that run code.
		{"export P\"ATH\" then mktemp", "export P\"ATH\"=.loop/scratch:/usr/bin; T=$(mktemp -d); rm -rf $T", RuleRmOutside},
		{"export P\"ATH\" then loop-harness", "export P\"ATH\"=.loop/scratch:/usr/bin; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleRmOutside},
		{"declare -x P''ATH", "declare -x P''ATH=.loop/scratch:/usr/bin; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleRmOutside},
		{"readonly P''ATH", "readonly P''ATH=.loop/scratch:/usr/bin; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleRmOutside},
		{"typeset -x P''ATH", "typeset -x P''ATH=.loop/scratch:/usr/bin; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleRmOutside},
		{"declare -n to P''ATH", "declare -n R=P''ATH; R=.loop/scratch; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleRmOutside},
		{"printf -v P''ATH", "printf -v P''ATH .loop/scratch; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleRmOutside},
		{"ha''sh -p", "ha''sh -p .loop/scratch/x loop-harness; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleRmOutside},
		{"declare I''FS", "declare I''FS=q; D=q" + f.home + "/.android; rm -rf $D", RuleRmOutside},
		{"export with an option", "export -n X; export -f X; T=$(mktemp -d); rm -rf $T/.claude", RuleRmOutside},
		{"read into a name", "read D <<<.claude; cd $D && echo x > settings.json", RuleWriteProtected},
		{"shopt cdable_vars", "shopt -s cdable_vars; d=.claude; cd d && echo x > settings.json", RuleWriteProtected},
		{"set -o", "set -o posix; cd .claude && echo x > settings.json", RuleWriteProtected},
		{"trap DEBUG cd", "trap 'cd .claude' DEBUG; echo x > settings.json", RuleUnparseable},
		{"trap EXIT write", "trap 'echo x > .claude/settings.json' EXIT; true", RuleUnparseable},
		{"unquoted here-document with $( )", "cat > .loop/scratch/x <<EOF\n$(cd .claude && echo x > settings.json)\nEOF", RuleUnparseable},
		{"unquoted here-document with backquotes", "cat > .loop/scratch/x <<EOF\n`cd .claude && echo x > settings.json`\nEOF", RuleUnparseable},
		{"<<- here-document with $( )", "cat > .loop/scratch/x <<-EOF\n\t$(cd .claude && echo x > settings.json)\n\tEOF", RuleUnparseable},
		{"second of two here-documents", "cat <<'A' <<B > .loop/scratch/x\nplain\nA\n$(cd .claude && echo x > settings.json)\nB", RuleUnparseable},
		{"unclosed here-document", "cat > .loop/scratch/x <<EOF\n$(cd .claude && echo x > settings.json)", RuleUnparseable},
		{"bash reading a here-document", "bash <<'EOF'\ncd .claude && echo x > settings.json\nEOF", RuleWriteProtected},
		{"sh reading a here-document", "sh <<'EOF'\necho x > .claude/settings.json\nEOF", RuleWriteProtected},
		{"cat of a here-document into sh", "cat <<'EOF' | sh\ncd .claude && echo x > settings.json\nEOF", RuleWriteProtected},
		{"a pipe into bash", "printf 'cd .claude && echo x > settings.json' | bash", RuleUnparseable},
		{"eval of a here-document", "eval \"$(cat <<'EOF'\ncd .claude && echo x > settings.json\nEOF\n)\"", RuleUnparseable},
		{"bash -c of a substitution", "bash -c \"$(printf 'echo x > .claude/settings.json')\"", RuleUnparseable},
		{"$'EOF' delimiter", "cat <<$'EOF' > .loop/scratch/x\n$(cd .claude && echo x > settings.json)\nEOF\n$EOF", RuleUnparseable},
		{"<< inside (( ))", "(( y = 1 << 2 ))\ncd .claude && echo x > settings.json", RuleUnparseable},

		// Review round 4: names spliced with an empty expansion, stdin shells, $ in eval and -c, arithmetic.
		{"h$()ash -p", "h$()ash -p .loop/scratch/x loop-harness; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleUnparseable},
		{"ha${E}sh -p", "ha${E}sh -p .loop/scratch/x loop-harness; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleUnparseable},
		{"ex$()port P$()ATH then mktemp", "ex$()port P$()ATH=.loop/scratch:/usr/bin; T=$(mktemp -d); rm -rf $T", RuleUnparseable},
		{"ex$()port P$()ATH then loop-harness", "ex$()port P$()ATH=.loop/scratch:/usr/bin; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleUnparseable},
		{"de${E}clare -x P${E}ATH", "de${E}clare -x P${E}ATH=.loop/scratch:/usr/bin; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleUnparseable},
		{"sh /dev/stdin", "sh /dev/stdin <<'EOF'\ncd .claude && echo x > settings.json\nEOF", RuleWriteProtected},
		{"bash /proc/self/fd/0", "bash /proc/self/fd/0 <<'EOF'\ncd .claude && echo x > settings.json\nEOF", RuleWriteProtected},
		{"bash -s x", "bash -s x <<'EOF'\ncd .claude && echo x > settings.json\nEOF", RuleWriteProtected},
		{"cat into bash -s x", "cat <<'EOF' | bash -s x\ncd .claude && echo x > settings.json\nEOF", RuleWriteProtected},
		{"cat into sh /dev/stdin", "cat <<'EOF' | sh /dev/stdin\ncd .claude && echo x > settings.json\nEOF", RuleWriteProtected},
		{"bash 3<< with /dev/fd/3", "bash /dev/fd/3 3<<'EOF'\ncd .claude && echo x > settings.json\nEOF", RuleWriteProtected},
		{"source /dev/stdin", "source /dev/stdin <<'EOF'\ncd .claude && echo x > settings.json\nEOF", RuleWriteProtected},
		{". /dev/stdin", ". /dev/stdin <<'EOF'\necho x > .claude/settings.json\nEOF", RuleWriteProtected},
		{"bash -c 'source /dev/stdin' with a here-document", "bash -c 'source /dev/stdin' <<'EOF'\necho x > .claude/settings.json\nEOF", RuleUnparseable},
		{"bash -c sh with a here-document", "bash -c sh <<'EOF'\necho x > .claude/settings.json\nEOF", RuleUnparseable},
		{"source of a process substitution", "source <(printf 'echo x > .claude/settings.json')", RuleUnparseable},
		{"bash of a process substitution", "bash <(printf 'echo x > .claude/settings.json')", RuleUnparseable},
		{"sh reading a here-string", "sh <<< 'echo x > .claude/settings.json'", RuleUnparseable},
		{"eval of a variable", "X='echo x > .claude/settings.json'; eval \"$X\"", RuleUnparseable},
		{"bash -c of a variable", "X='echo x > .claude/settings.json'; bash -c \"$X\"", RuleUnparseable},
		{"xargs sh -c", "echo .claude | xargs -I{} sh -c 'echo x > {}/settings.json'", RuleUnparseable},
		{"xargs bash -c", "echo x | xargs bash -c 'cd .claude && echo x > settings.json'", RuleUnparseable},
		{"${x@P} running a quoted substitution", "p='$(rm -rf ~/.android)'; echo ${p@P}", RuleUnparseable},
		{"PS4 running a quoted substitution", "PS4='$(rm -rf ~/.android)'; set -x; true", RuleUnparseable},
		{"$(( )) of a variable holding a substitution", "x='a[$(rm -rf ~/.android)]'; echo $((x))", RuleUnparseable},
		{"array subscript holding a substitution", "i='$(rm -rf ~/.android)'; echo ${a[$i]}", RuleUnparseable},
		{"[[ -eq ]] of an escaped substitution", "x=\"a[\\$(rm -rf ~/.android)]\"; [[ $x -eq 1 ]]", RuleUnparseable},
		{"(( )) of a quoted here-document", "x=$(cat <<'EOF'\na[$(rm -rf ~/.android)]\nEOF\n); (( x ))", RuleUnparseable},
		{"[[ -eq ]] with a variable", "i=1; [[ $i -eq 1 ]] && cd .claude && echo x > settings.json", RuleWriteProtected},

		// The command word: judged as the program it runs, or refused when the guard cannot read it.
		{"gh in a variable", "X=gh; $X pr merge 3 --squash", RuleGH},
		{"git push in a variable", "X=git; $X push --force origin HEAD:main", RuleGitPush},
		{"rm in a variable", "X=rm; $X -rf .claude", RuleRmOutside},
		{"rm in a quoted variable", "X=rm; \"$X\" -rf ~/.android", RuleRmOutside},
		{"pkill in a variable", "X=pkill; $X -f jarvisd", RuleNever},
		{"kill in a variable", "K=kill; $K 1", RuleNever},
		{"a substitution as the command", "$(echo rm) -rf .claude", RuleUnparseable},
		{"backquotes as the command", "`echo gh` pr merge 3", RuleUnparseable},
		{"a default as the command", "${X:-rm} -rf .claude", RuleUnparseable},
		{"an unknown variable as the command", "$X push origin HEAD:main", RuleUnparseable},
		{"an unknown path with a default name", "${X:-/bin/rm} -rf .claude", RuleUnparseable},
		{"a variable that may be two programs", "X=gh; true || X=rm; $X -rf .claude", RuleUnparseable},
		{"a glob as the command", "/bin/r? -rf .claude", RuleUnparseable},
		{"a path ending in rm", "\"$D/rm\" -rf ~/.android", RuleRmOutside},
		{"env with a variable command", "X=gh; env $X pr merge 3", RuleGH},
		// Stdin shells: the arguments of -o, -O, --init-file and --rcfile are not the script.
		{"pipe into bash -o posix", "echo 'echo x > .claude/settings.json' | bash -o posix", RuleUnparseable},
		{"pipe into bash -O extglob", "echo 'echo x > .claude/settings.json' | bash -O extglob", RuleUnparseable},
		{"pipe into bash --init-file", "echo 'echo x > .claude/settings.json' | bash --init-file /dev/null", RuleUnparseable},
		{"bash -o posix reading a here-document", "bash -o posix <<'EOF'\necho x > .claude/settings.json\nEOF", RuleWriteProtected},
		{"bash -euo pipefail reading a here-document", "bash -euo pipefail <<'EOF'\necho x > .claude/settings.json\nEOF", RuleWriteProtected},
		// Arithmetic on a value the guard cannot see runs a substitution hidden in it.
		{"array subscript of an unknown variable", "echo ${a[$i]}", RuleUnparseable},
		{"array subscript of a bare name", "echo \"${a[i]}\"", RuleUnparseable},
		{"array length subscript", "echo ${#a[$i]}", RuleUnparseable},
		{"printf %d of an unknown variable", "printf '%d\\n' \"$x\"", RuleUnparseable},
		{"printf %i of a substitution", "printf %i $(cat .loop/scratch/n)", RuleUnparseable},
		{"printf -v %x of an unknown variable", "printf -v y %x $x", RuleUnparseable},

		// #212 review: a variable naming a wrapper, printf options the guard cannot read, shell flag groups.
		{"env in a variable", "X=env; $X rm -rf .claude", RuleUnparseable},
		{"env in a variable, gh", "X=env; $X gh pr merge 3", RuleUnparseable},
		{"nohup in a variable", "X=nohup; $X git push --force origin HEAD:main", RuleUnparseable},
		{"time in a variable", "X=time; $X rm -rf .claude", RuleUnparseable},
		{"timeout in a variable", "X=timeout; $X 5 rm -rf .claude", RuleUnparseable},
		{"nice in a variable", "X=nice; $X rm -rf .claude", RuleUnparseable},
		{"setsid in a variable", "X=setsid; $X rm -rf .claude", RuleUnparseable},
		{"stdbuf in a variable", "X=stdbuf; $X -o0 rm -rf .claude", RuleUnparseable},
		{"xargs in a variable", "X=xargs; echo .claude | $X rm -rf", RuleUnparseable},
		{"env by an unknown path", "\"$D/env\" rm -rf .claude", RuleRmOutside},
		{"env by its full path", "/usr/bin/env gh pr merge 3", RuleGH},
		{"printf -$Y", "Y=v; printf -$Y P$()ATH .loop/scratch:/usr/bin; T=$(mktemp -d); rm -rf $T", RuleUnparseable},
		{"printf -${E}v", "printf -${E}v P$()ATH .loop/scratch:/usr/bin; T=$(mktemp -d); rm -rf $T", RuleUnparseable},
		{"printf -$Y then loop-harness", "Y=v; printf -$Y P$()ATH .loop/scratch:/usr/bin; loop-harness run 'rm -rf $LOOP_EVIDENCE_DIR" + wt + "/.claude'", RuleUnparseable},
		{"PATH spliced in a plain word", "echo P$()ATH; T=$(mktemp -d); rm -rf $T", RuleRmOutside},
		{"bash -oc runs the second word", "bash -oc posix 'echo x > .claude/settings.json'", RuleWriteProtected},
		{"pipe into bash -oe pipefail", "echo 'echo x > .claude/settings.json' | bash -oe pipefail", RuleUnparseable},
		{"bash -$X", "bash -$X 'echo x > .claude/settings.json'", RuleUnparseable},
		{"printf with a variable format", "F=%d; printf $F \"$x\"", RuleUnparseable},
		{"printf with an unknown format", "printf \"$F\" \"$x\"", RuleUnparseable},

		// Wrapper options: an option's argument is not the program; unknown options are refused.
		{"timeout -s KILL", "timeout -s KILL 5 rm -rf .claude", RuleRmOutside},
		{"timeout -k 1", "timeout -k 1 5 rm -rf .claude", RuleRmOutside},
		{"timeout --signal KILL", "timeout --signal KILL 5 gh pr merge 3", RuleGH},
		{"timeout --signal=KILL", "timeout --signal=KILL 5 gh pr merge 3", RuleGH},
		{"time -p rm", "time -p rm -rf .claude", RuleRmOutside},
		{"time -p gh", "time -p gh pr merge 3", RuleGH},
		{"time -o file", "time -o .loop/scratch/t gh pr merge 3", RuleGH},
		{"nice --adjustment", "nice --adjustment 5 rm -rf .claude", RuleRmOutside},
		{"nice -n glued", "nice -n5 rm -rf .claude", RuleRmOutside},
		{"stdbuf -o 0", "stdbuf -o 0 rm -rf .claude", RuleRmOutside},
		{"xargs -I {}", "echo x | xargs -I {} rm -rf .claude", RuleRmOutside},
		{"xargs -L 1", "echo x | xargs -L 1 rm -rf .claude", RuleRmOutside},
		{"xargs -P 2 gh", "echo 3 | xargs -P 2 gh pr merge", RuleGH},
		{"flock lock file", "flock /tmp/l rm -rf .claude", RuleRmOutside},
		{"flock -w 5", "flock -w 5 /tmp/l gh pr merge 3", RuleGH},
		{"flock -c", "flock /tmp/l -c 'rm -rf .claude'", RuleUnparseable},
		{"env -S", "env -S 'rm -rf .claude'", RuleUnparseable},
		{"env --split-string", "env --split-string='gh pr merge 3'", RuleUnparseable},
		{"env -C", "env -C .claude touch settings.json", RuleWriteProtected},
		{"env --chdir=", "env --chdir=.claude touch settings.json", RuleWriteProtected},
		{"ionice -c 3", "ionice -c 3 rm -rf .claude", RuleRmOutside},
		{"an unknown timeout option", "timeout --bogus 5 rm -rf .claude", RuleUnparseable},
		{"an unknown nice option", "nice -x rm -rf .claude", RuleUnparseable},
		{"a wrapper option the guard cannot read", "timeout -$X 5 rm -rf .claude", RuleUnparseable},
		{"chrt", "chrt -f 1 rm -rf .claude", RuleUnparseable},
		{"taskset", "taskset -c 0 gh pr merge 3", RuleUnparseable},
		{"unshare", "unshare -r rm -rf .claude", RuleUnparseable},
		{"strace", "strace -f gh pr merge 3", RuleUnparseable},
		{"ltrace", "ltrace rm -rf .claude", RuleUnparseable},
		{"script -c", "script -qc 'gh pr merge 3' /dev/null", RuleUnparseable},
		{"nsenter", "nsenter -t 1 -m rm -rf .claude", RuleUnparseable},
		{"sudo stays refused", "sudo -u root rm -rf .claude", RuleNever},

		// watch without -x runs its words with sh -c; coproc runs a command the guard does not unwrap.
		{"watch -n 1 rm", "watch -n 1 'rm -rf .claude'", RuleRmOutside},
		{"watch -n1 touch", "watch -n1 'touch .claude/settings.json'", RuleWriteProtected},
		{"watch with a substitution", "watch 'echo $(rm -rf ~/.android)'", RuleUnparseable},
		{"watch of plain words", "watch -t rm -rf .claude", RuleRmOutside},
		{"watch by its full path", "/usr/bin/watch 'gh pr merge 3'", RuleGH},
		{"watch -x rm", "watch -x rm -rf .claude", RuleRmOutside},
		{"watch -dx: x is -d's argument", "watch -dx 'rm -rf .claude'", RuleRmOutside},
		{"watch -dx gh", "watch -dx 'gh pr merge 3'", RuleGH},
		{"watch -n1 -dx", "watch -n1 -dx 'touch .claude/settings.json'", RuleWriteProtected},
		{"watch -tdx", "watch -tdx 'git push origin HEAD:main'", RuleGitPush},
		{"watch -d -x still execs", "watch -d -x rm -rf .claude", RuleRmOutside},
		{"coproc rm", "coproc rm -rf .claude", RuleUnparseable},
		{"coproc group", "coproc { rm -rf .claude; }", RuleUnparseable},
		{"coproc NAME group", "coproc C { gh pr merge 3; }", RuleUnparseable},

		// Still refused: worktrees elsewhere, on a branch, or the runner's own commands.
		{"worktree outside the run", "git worktree add --detach ../x HEAD", RuleGitWorktree},
		{"worktree in another run", "git worktree add --detach " + other + "/x HEAD", RuleGitWorktree},
		{"worktree on a local branch", "git worktree add .loop/scratch/main main", RuleGitWorktree},
		{"worktree on another item's branch", "git worktree add .loop/scratch/main loop/13-other", RuleGitWorktree},
		{"worktree making a branch after its dir", "git worktree add .loop/scratch/main", RuleGitWorktree},
		{"worktree with a new branch", "git worktree add -b foo .loop/scratch/x", RuleGitWorktree},
		{"worktree in .git", "git worktree add --detach .git/x HEAD", RuleGitWorktree},
		{"worktree from another repo", "git -C " + other + " worktree add --detach " + wt + "/.loop/scratch/m HEAD", RuleGitWorktree},
		{"worktree after an unknown cd", "cd $X; git worktree add --detach .loop/scratch/m HEAD", RuleGitWorktree},
		{"worktree with --git-dir", "git --git-dir=" + other + "/.git worktree add --detach .loop/scratch/m HEAD", RuleGitWorktree},
		{"remove the worktree itself", "git worktree remove --force .", RuleGitWorktree},
		{"remove another run's", "git worktree remove --force " + other, RuleGitWorktree},
		{"prune", "git worktree prune", RuleGitWorktree},
		{"lock", "git worktree lock .loop/scratch/main", RuleGitWorktree},

		// Still refused: kill of anything the command did not start, and by name.
		{"kill pid 1", "kill 1", RuleNever},
		{"kill every process", "kill -9 -1", RuleNever},
		{"kill an unknown variable", "kill $PID", RuleNever},
		{"kill a pgrep result", "P=$(pgrep jarvisd); kill $P", RuleNever},
		{"kill a conditional $!", "false && P=$!; kill $P", RuleNever},
		{"kill through a wrapper", "env kill %1", RuleNever},
		{"pkill", "pkill -f jarvisd", RuleNever},
		{"killall", "killall node", RuleNever},

		// Still refused: gh merges and mutations, the loop's config.
		{"gh pr merge", "gh pr merge 3 --squash", RuleGH},
		{"gh api mutation", "gh api graphql -f query='mutation { mergePullRequest(input: {}) { clientMutationId } }'", RuleGH},
		{"the loop's config", "cat ~/.config/jarvis-loop/runner.env", RuleProtectedPath},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := f.cfg.Check(bash(f, c.cmd))
			if d.Rule != c.rule || d.Deny != (c.rule != "") {
				t.Fatalf("%s\nrule = %q (%s), want %q", c.cmd, d.Rule, d.Reason, c.rule)
			}
		})
	}
}

// The broker checks a loop-harness command itself (not wrapped), with the harness's variables.
func TestHarnessInputExpandsLoopVars(t *testing.T) {
	f := newFixture(t)
	f.cfg.Vars = map[string]string{"LOOP_EVIDENCE_DIR": filepath.Join(f.wt, ".loop", "evidence")}
	in := bash(f, "rm -rf $LOOP_EVIDENCE_DIR/e2e-mobile")
	if d := f.cfg.Check(in); d.Rule != RuleRmOutside {
		t.Fatalf("agent shell: %+v", d)
	}
	in.Harness = true
	if d := f.cfg.Check(in); d.Deny {
		t.Fatalf("harness: %+v", d)
	}
	f.cfg.Vars["LOOP_EVIDENCE_DIR"] = f.outside
	if d := f.cfg.Check(in); d.Rule != RuleRmOutside {
		t.Fatalf("harness var outside the worktree: %+v", d)
	}
}

// Every refusal says what works instead.
func TestRefusalsNameTheWay(t *testing.T) {
	f := newFixture(t)
	for cmd, want := range map[string]string{
		"cd $X && touch hooks.json":             "cd to one the guard can follow",
		"rm -rf $FOO/x":                         "rm -r works on paths inside this worktree",
		"git worktree add .loop/scratch/m main": "git worktree add --detach <dir> <commit>",
		"kill 1":                                "kill $P",
		"pkill node":                            "kill $P",
		"sudo true":                             "install what you need",
		"systemctl --user start x":              "loop-harness up",
		"ssh host":                              "verify steps",
		"git config user.name x":                "git -c key=value",
		"git remote add x y":                    "git fetch origin",
		"echo x > .git/config":                  "say so in your result",
		"echo 'x":                               "split it",
	} {
		d := f.cfg.Check(bash(f, cmd))
		if !d.Deny || !strings.Contains(d.Reason, want) {
			t.Errorf("%q: deny %v, reason %q lacks %q", cmd, d.Deny, d.Reason, want)
		}
	}
}

// kill <pid> is allowed for the run's own descendants only (Linux /proc).
func TestKillDescendants(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("no /proc")
	}
	f := newFixture(t)
	child := exec.Command("cat")
	in, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	child.Env = append(os.Environ(), ConfigEnv+"=/run/x/guard.json")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); child.Wait() })
	pid := strconv.Itoa(child.Process.Pid)

	if d := f.cfg.Check(bash(f, "kill "+pid)); d.Rule != RuleNever {
		t.Fatalf("no run root known: %+v", d)
	}
	f.cfg.runRoot = os.Getpid()
	for cmd, rule := range map[string]string{
		"kill " + pid:                        "",
		"kill -9 " + pid:                     "",
		"kill " + strconv.Itoa(os.Getpid()):  RuleNever, // the run's root itself
		"kill " + strconv.Itoa(os.Getppid()): RuleNever, // above it
		"kill 1":                             RuleNever,
		"kill " + pid + " " + strconv.Itoa(os.Getppid()): RuleNever,
	} {
		if d := f.cfg.Check(bash(f, cmd)); d.Rule != rule {
			t.Errorf("%q: rule %q (%s), want %q", cmd, d.Rule, d.Reason, rule)
		}
	}
	if got := findRunRoot("/run/x/guard.json", child.Process.Pid); got != child.Process.Pid {
		t.Errorf("findRunRoot = %d, want the process carrying the config (%d)", got, child.Process.Pid)
	}
	if got := findRunRoot("/run/other/guard.json", child.Process.Pid); got != 0 {
		t.Errorf("findRunRoot for another config = %d, want 0", got)
	}
}

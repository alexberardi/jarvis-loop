# The guard follows cd and known variables; worktrees and kill of the run's own (2026-12-24)

**Asked:** "this is not a software factory at all. it's far too manual. far too much friction."
`loop-guard` refused agents 151 times in three days, each costing turns or becoming a question.
Most were safe commands it could not read: 86 `write_protected` ("a write to a relative path after
cd cannot be checked"), 27 `rm_outside` ("rm -r with an unexpanded variable"), 22 `git_worktree`,
8 `kill`. Fix the friction without opening holes.

## Decision

The guard protects what it did (the worktree's `.git`, `.claude`, `.mcp.json`, `.loop/brief.md`
and trusted files; `rm -r` outside the run's area; the user's checkouts, secrets and loopd; pushes,
merges, mutations), and more: `rm` of those protected paths, or `rm -r` of a directory holding one
(`rm -rf .git`, `rm -rf .`, the worktree itself), was allowed before and is refused now. It also
*reads* more of a command before deciding (`internal/guard/state.go`). Allowed now that was
refused before: relative writes after a cd it can follow, `rm -r` through variables it knows and in
a `$(mktemp -d)` dir, detached worktrees in the run's area, and kill of the run's own processes.

- **Fail closed: a syntax allowlist first** (`simple` in `state.go`, after two security review
  rounds on #207 each found bypasses of the same kinds). Everything below that is new (following a
  cd, expanding variables, trusting `$(mktemp -d)` and `$!`, the `LOOP_*` variables under
  `loop-harness run`) applies only when the **whole** command passes it; otherwise the guard reads
  the command as before 2026-12-24 (only a literal absolute cd is followed, with the old directory
  kept; no variable is known). A nested script (`bash -c`, `loop-harness run`, a substitution)
  inherits a failure and is checked against the list itself. The list rejects:
  - a line break between commands (a trailing one, and the break that starts a here-document body
    after a plain command, are fine; an opener line ending in `||`, `&&`, `|` or `(` is not), a
    backslash continuation, `|&`;
  - a function definition, `function`, `alias`, `eval`, `source`/`.`, `exec`, `trap`, `shopt`;
  - builtins that set a variable by a name the guard would have to read: `declare`, `typeset`,
    `readonly`, `local`, `read`, `mapfile`/`readarray`, `getopts`, `printf -v`, and `export` with an
    option or a name that is not a plain identifier (plain `export NAME=value` passes);
  - `set` with anything but `-e`, `-u`, `-x`, `-v` and `-o pipefail` (and their `+` forms), so
    `set -euo pipefail` passes and `set -o posix` or `set -- …` does not;
  - a command name, or the name part of an assignment or of an `export`-style argument, holding
    `$`, a backquote or a substitution (bash drops an empty `$()` or `${E}` before it reads the
    name, so `h$()ash` is `hash` and `ex$()port P${E}ATH=…` sets `PATH`);
  - `((`, `$((`, `${x@P}`, `PS4`, and `[[ … -eq … ]]` (arithmetic and prompt expansion evaluate
    text again);
  - the names `PATH`, `IFS`, `CDPATH`, `hash`, `enable` anywhere (they change which program a name
    runs or how words split), read on the text with `'`, `"` and `\` removed and on the parsed words,
    as bash does for names (`export P"ATH"=…`, `ha''sh`);
  - an unquoted here-document whose body holds `$(` or a backquote;
  - an array assignment `X=(`, ANSI-C quoting `$'…'`;
  - `command`/`builtin` with options, anything but `builtin`/`command` (`env`, `nohup`, an
    assignment) before a cd, a cd with more than one word or with an option (bare `cd -` and `popd`
    are fine; they stop the following anyway).
  The textual checks skip here-document bodies (data), so `python3 - <<'EOF'` with `t=(1, 2)` in it
  still passes. Assignments in substitutions, subshells, groups or branches never feed the
  expansion (below).
- **cd is followed** to an absolute path, a relative one, `$TMPDIR`, `$HOME`, `$PWD` or a variable
  it knows. As before, every directory the shell may be in is kept (a cd may fail and leave the old
  one); new: after `cd X &&` the commands chained by `&&` (in the same parentheses) run only in X,
  and only when that cd really ran in this shell: not after an earlier `||` in the same and-or list
  (`true || cd /tmp && …` runs `…` without the cd), not in a pipeline (a subshell), not under `!`,
  not behind a wrapper other than `builtin`/`command` (`env cd`, `nohup cd` run `/usr/bin/cd`), and
  not to `$TMPDIR` (unset, `cd $TMPDIR` goes home or nowhere). Otherwise the old directories
  still count.
  Logical and physical (symlink) targets both count. It stops following (a relative path is then
  refused, as before) at `cd -`, `popd`, an unknown variable, a glob, `CDPATH`, `eval`/`source`, a
  cd inside a loop, branch or `{}` group (a loop re-runs the commands before it in the new
  directory), and any cd next to a function definition (the body runs where it is called).
- **Variables are expanded** when the guard can know every value:
  - set in the same command, exactly once, by an assignment that always runs in this shell (not
    after `&&`/`||`, not in a pipeline, subshell, loop or branch); its value expanded the same way.
    `T=$(mktemp -d)` is "a new dir under `$TMPDIR`"; `P=$!` is "a pid this command started".
  - `$HOME` (the run's home) and `~`/`~/…`, `$PWD` (the directories above) and `$TMPDIR`. `~-`,
    `~+` and `~user` are other directories: unknown.
  - A value with whitespace or a glob character is unknown (unquoted, the shell splits and globs
    it: `D="x $HOME/.android"; rm -rf $D` removes two paths), and nothing is known in a command that
    sets `IFS`.
  - `LOOP_WORKTREE`, `LOOP_EVIDENCE_DIR`, `LOOP_SANDBOX`, `LOOP_HARNESS_DIR` **only under
    `loop-harness run`**, from `vars` the runner now writes into `guard.json` (the broker passes
    `Input.Harness`). Only the bare name counts (`./loop-harness` is some other program), a command
    that defines a function or alias named `loop-harness` is refused (it would run in the agent's
    shell, where the variables are unset), and a command that can assign unseen (`eval`) gets no
    expansion inside `loop-harness run` either. The agent's own shell does not have them, so there `$LOOP_EVIDENCE_DIR` stays
    unknown: expanding it would judge `rm -rf $LOOP_EVIDENCE_DIR/x` when the shell runs `rm -rf /x`.
  - A name the command spells anywhere other than as `$NAME`/`${NAME}` (a second assignment, `for
    NAME`, `read NAME`, `export NAME`, `${NAME:=x}`) is unknown, and nothing is known when the
    command can assign without spelling the name (`eval`, `source`, `let`, `((`, an indirect
    `declare`/`read`/`printf -v`/`export`). Unknown is refused for `rm -r`, `cd`, `git -C`, and as
    before only text-matched for a redirection.
- **Why not the environment the hook runs in** (as asked): the hook's environment is claude's, not
  the agent's shell. Claude Code's sandbox sets the shell's `$TMPDIR` itself, and the `LOOP_*` paths
  exist only in the harness fence. Reading the hook's values would judge a different path from the
  one the shell uses. So `$TMPDIR` is a placeholder for "some temp dir outside the worktree":
  relative writes under it are not the guard's (the OS sandbox bounds them). `$TMPDIR` is shared by
  every Claude session on the box (the user's and other runs' scratch), so `rm -r` there is allowed
  only for a dir the same command made with `T=$(mktemp -d)`; `rm -r $TMPDIR/<anything else>`,
  `$TMPDIR`, `$TMPDIR/*` and `$TMPDIR/..` are refused.
- **git worktree:** `add --detach <dir> [<commit>]` (or without `--detach` when the commit is a
  remote-tracking ref, a tag, `HEAD~n` or a sha, which git checks out detached anyway) and
  `remove [--force] <dir>` are allowed when git runs inside the run's worktree (so the mirror is the
  run's own repo) and `<dir>` resolves strictly inside the worktree (not a protected path), the
  scratch dir or `$TMPDIR` (`remove` there only for a `$(mktemp -d)` dir: another session's could
  be registered in the same mirror). `GIT_DIR`, `GIT_WORK_TREE` or `GIT_COMMON_DIR` anywhere in the
  command (or the hook's environment) refuses it: git would act on another repository. A worktree on
  a local branch is refused: it would hold that branch in
  the shared mirror (another item's, or the base). `prune`, `move`, `lock`, `repair`, `--git-dir`
  and `-b` stay refused; the runner prunes the mirror after every run, so a nested worktree the
  agent leaves behind costs nothing.
- **kill** is allowed for what the run started: `$!`, a variable set once to `$!`, a job (`%1`), or
  a pid whose parent chain reaches the run's claude process (Linux `/proc`; the hook finds that
  process as its topmost ancestor whose environment carries this run's `LOOP_GUARD_CONFIG`). Not the
  root itself, not pid 1 or negatives (process groups), not through a wrapper (`env kill`). `pkill`,
  `killall`, `skill` stay refused (they match by name). On macOS, and in the harness broker, only
  `$!` and jobs pass. The Claude Code deny rules that spelled out every `kill` but `-0` are gone:
  the guard is the precise check, as it already was for `kill -0`.
- **Every refusal names the supported way** (an absolute path, `cmd & P=$!; kill $P`,
  `git worktree add --detach`, `git -c k=v`, loop-harness, the result), and the shared suffix now
  says the named way is fine to use; getting the refused thing done another way still is not.
- The build, review, triage and QA skills say what the guard follows, so agents stop working
  around it.

- **Removals the guard did not see before** (also on main): `rm` with an option word it cannot read
  (`F=-rf; rm $F x`, `rm -$F x`) counts as `rm -r` with an unknown path; `unlink` is judged as rm;
  `find … -delete` or `-exec rm` is judged as `rm -r` of its starting points; `xargs rm` is refused
  (paths from input); `git clean -x`/`-X` is refused (it deletes the ignored `.loop/`); `mv` of a
  protected path is refused. `command -p cd` / `command -- cd` are read as cd (the flags used to hide
  it). A write target in `$'…'` is refused on any reading.
- **Code the guard cannot place is refused** (round 3; also on main): a `trap` whose body changes
  directory or writes (it runs at a time the guard cannot place); an unquoted here-document whose
  body holds `$(` or a backquote (they run; quote the delimiter); a here-document without its closing
  delimiter, or with `$` or a backquote in the delimiter (`<<$'EOF'` ends at `EOF` in bash); `<<` in a
  command with `((` (a shift there, not a here-document); `eval` or `bash -c` of a substitution. A
  shell reading its script from stdin (`bash <<'EOF'`, `cat <<'EOF' | sh`) has the here-document
  checked as a script; any other pipe into a shell is refused.
- **Round 4** (also on main): a shell reads its script from stdin after `-s` (the rest are
  arguments) and from `-`, `/dev/stdin`, `/dev/fd/N` or `/proc/<pid>/fd/N`; so does `source`/`.`
  of those paths. That script is known only as a here-document on the same command or a `cat` of one
  piped in, and is then checked; otherwise (a nested shell, whose stdin is its parent's, a
  here-string or `<` redirection, a here-document on an enclosing group) it is refused. A shell,
  `source` or `.` of a process substitution or a variable (`bash <(…)`) is refused, and the parser
  now keeps a process substitution as a word. `eval` and `-c` scripts holding `$` or a backquote
  are refused: the outer or the inner shell expands them (`bash -c 'echo $HOME'` is refused too;
  run it directly). `xargs … sh -c` is refused. A substitution hidden from the parser (single
  quotes, `\$(` in double quotes, a quoted here-document) in a command that evaluates text again
  (arithmetic, an array subscript, `let`, `declare`, `[[`, `${x@P}`, `PS4`) is refused: bash runs
  it there.

## Evidence

Replaying this dev box's own refusal reports (`~/.cache/jarvis-loop/work/runs/*/refusals.jsonl`,
each against its run's `guard.json`; reports keep 300 characters, so a cut command was replayed up
to its last complete line, and rows where that cut removed the refused part are not counted):

Final numbers, with the allowlist (more runs than the first count; cut rows excluded):

| rule | refused before | still refused | why still refused |
| --- | --- | --- | --- |
| write_protected | 118 | 5 | 2 define a shell function next to a cd, 2 are multi-line commands with a relative cd (strict reading), 1 edits a trusted file |
| rm_outside | 31 | 8 | 6 `rm -r` in the shared `$TMPDIR` (`cd $TMPDIR && rm -rf x`, `b=$TMPDIR/x; rm -rf $b`), 2 multi-line commands |
| git_worktree | 37 | 3 | `cd ../../..` after a `;` whose earlier cd may have failed (could be outside the worktree) |
| denied_command | 10 | 4 | `systemctl`, `systemd-run` and `adb` (deliberate); the reports cut the other 6 before their `kill`, so the kill forms are proven by the test table instead |

`internal/guard/friction_test.go` holds the real commands (now allowed) and the dangerous variants
(still refused).

## Left as it was

- Writes that land outside the worktree through bash stay the OS sandbox's (as before); the file
  tools' `write_outside` is unchanged.
- A symlink the same command creates (`ln -s .git g; cd g`) is not followed, because it does not
  exist yet when the guard looks; this was already true of `ln -s .git g; touch g/hooks/x`. The guard
  is a second line behind the OS sandbox, not an interpreter: a script fed to python can write
  anywhere the sandbox lets it.
- A literal `'$TMPDIR'` in single quotes is read as the variable (the parser drops quotes); the
  guard then judges a temp-dir path where the shell would use a directory literally named so.

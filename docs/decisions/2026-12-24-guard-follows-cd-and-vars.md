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

## Evidence

Replaying this dev box's own refusal reports (`~/.cache/jarvis-loop/work/runs/*/refusals.jsonl`,
each against its run's `guard.json`; reports keep 300 characters, so a cut command was replayed up
to its last complete line, and rows where that cut removed the refused part are not counted):

| rule | refused before | still refused | why still refused |
| --- | --- | --- | --- |
| write_protected | 115 | 3 | 2 define a shell function next to a cd (deliberate); 1 edits a trusted file |
| rm_outside | 34 | 0 (before the review fixes) | after them, an `rm -r` in a shared `$TMPDIR` dir is refused again |
| git_worktree | 37 | 2 | `cd ../../..` after a `;` whose earlier cd may have failed (could be outside the worktree) |
| denied_command | 11 | 4 | `systemctl`, `systemd-run` and `adb` (deliberate); the reports cut the other 7 before their `kill`, so the kill forms are proven by the test table instead |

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

# The guard judges the command word it cannot read literally (2026-12-24)

**Found** in the final review of #207: when a command's name is not a literal, `loop-guard` looked up
the rules under the name `$X`, which matched none, so nothing about the command was checked. On main
`X=gh; $X pr merge 3 --squash`, `X=git; $X push --force origin HEAD:main`, `X=rm; $X -rf .claude`,
`X=pkill; $X -f jarvisd`, `$(echo rm) -rf .claude` and `` `echo gh` pr merge 3 `` all passed.

## Decision

`commandName` in `internal/guard/guard.go` decides which program a command word runs, before any
rule looks at it:

1. A literal word is itself. A glob in the name (`/bin/r? …`) is refused: the rules match by name.
2. A word whose value the guard knows (the expansion of
   [2026-12-24-guard-follows-cd-and-vars](2026-12-24-guard-follows-cd-and-vars.md)) is judged as that
   program: `X=gh; $X pr merge` is `gh pr merge`. When the values could be different programs
   (`X=gh; true || X=rm; $X …`), it is refused.
3. Otherwise, a literal name after the last `/` is the program: `"$VENV/bin/python"` is python,
   `"$GOBIN/golangci-lint"` is golangci-lint, `"$D/rm"` is rm.
4. Anything else is refused, with the literal way named: a bare unknown `$X`, `${X:-rm}`, `$(…)`,
   backquotes.

For (2), the syntax allowlist (`simple`) now lets a command word that is exactly `$NAME` or `${NAME}`
through, but only when every assignment to `NAME` in the command is a literal program name and none
of them is a builtin the allowlist judges by name (`cd`, `export`, `declare`, `hash`, `eval`, `set`,
…). Spliced names (`h$()ash`) still fail it, as before. `command -v`/`-V` only looks a name up, so
it runs nothing (`command -v $c` in a loop stays allowed).

Also:

- The stdin-shell check skips the argument of bash's `-o`, `-O`, `--init-file` and `--rcfile` (and
  a combined flag ending in `o`, such as `-euo pipefail`). So `… | bash -o posix` and
  `bash -o posix <<'EOF'` are stdin scripts, checked or refused as in #207.
- Arithmetic on a value the guard cannot see is refused. Bash evaluates an array subscript
  (`${a[$i]}`, `${a[i]}`, `${#a[$i]}`) and the arguments of printf's integer conversions
  (`%d %i %o %u %x %X %c`) as arithmetic, and that runs a substitution hidden in the value. A literal
  subscript, `@`/`*`, or a variable set in the same command to a number passes.
- `printf` without `-v` no longer turns off expansion for the whole command: only `-v` assigns.

## Evidence

The refused rows are in `internal/guard/friction_test.go` (a variable, a substitution, a default
and a glob as the command; stdin shells with `-o`/`-O`/`--init-file`; subscripts and printf). The
allowed rows include `VENV=.venv; "$VENV/bin/python" -m pytest`, `"$GOBIN/golangci-lint" run` and
`bash -c 'echo hi'`.

Replaying this box's refusal logs gives the same result on this branch as on main, row for row. The
one difference along the way (`command -v $c` in a loop) is what led to the `command -v` change.

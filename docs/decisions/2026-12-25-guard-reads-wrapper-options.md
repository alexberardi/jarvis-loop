# The guard reads wrapper options from a table and refuses the rest (2026-12-25)

**Found** in the review of #212: `stripWrappers` knew only that `-n`, `-c` and `-u` take an
argument. Any other option's argument was read as the program, so no rule applied and bash ran the
real command. On main, `timeout -s KILL 5 rm -rf .claude`, `time -p gh pr merge 3`,
`xargs -I {} rm …`, `flock /tmp/l rm …`, `env -S 'rm -rf .claude'` and `env -C .claude touch
settings.json` were all allowed.

## Decision

`unwrap` in `internal/guard/guard.go` reads each wrapper's options from a table (`wrappers`):
the short options that take an argument (glued or as the next word), the short flags, and the long
options (`--opt=value` or `--opt value`).

| wrapper | options with an argument | flags | before the command |
| --- | --- | --- | --- |
| timeout | -s -k --signal --kill-after | -v --verbose --foreground --preserve-status | the duration |
| nice | -n --adjustment | -N (old form) | |
| stdbuf | -i -o -e --input --output --error | | |
| ionice | -c -n -p -P -u and the long forms | -t --ignore | |
| xargs | -I -L -P -d -a -E -s -n and the long forms | -0 -r -t -p -x -o and the long forms | |
| flock | -w -E --timeout --wait --conflict-exit-code | -s -x -n -u -o -F and the long forms | the lock file |
| env | -u --unset, -C --chdir | -i -0 -v, `-`, NAME=value | |
| time | -f -o --format --output | -p -a -v -q | |
| watch | -n -q --interval | -t -b -e -g -c -x -p -d -w -C | |
| setsid | | -c -f -w | |
| exec | -a | -c -l | |
| nohup, noglob | | | |

- An option the table does not know is refused, and so is an option the guard cannot read
  (`timeout -$X`). The refusal names the way: put the command first, or drop the wrapper.
- `env -S`/`--split-string` and `flock -c`/`--command` are refused: they run a command line the
  guard does not see. An option after flock's lock file or timeout's duration (`flock file -c …`)
  is refused for the same reason.
- `env -C`/`--chdir` counts as a cd the guard does not follow: relative paths after it are
  refused, as after any unfollowed cd.
- `chrt`, `taskset`, `unshare`, `strace`, `ltrace`, `script` and `nsenter` in front of a command
  are refused: they run it in a way the guard does not follow (a scheduler, another namespace, a
  tracer, a pty).
- `sudo` and `doas` are not unwrapped: they stay refused by name.

A command whose wrapper fails these checks also fails the syntax allowlist (`simple`), so it never
gets the fast path.

**watch and coproc** (review of #214, also on main):
- Without `-x`, watch joins its words and runs them with `sh -c`, so the guard judges the command
  as `sh -c '<joined words>'`, exactly as a `bash -c` script is judged. That means `$` or a
  substitution in it is refused, and the rest is checked as a script. With `-x`, watch runs the
  command itself, and it is unwrapped like any wrapper.
- `coproc` in front of a command or a group (`coproc rm …`, `coproc { …; }`, `coproc NAME { …; }`)
  is refused, like the other launchers above. No refusal in the friction logs uses it.

## Evidence

`internal/guard/friction_test.go` has a refused row for each case above. 28 of the 32 fail on main;
the other 4 were already refused there. Allowed rows keep `timeout 60 go test`, `nice -n 10 go
test`, `env GOFLAGS=… go test`, `env -u`, `time -p`, `stdbuf -oL`, `xargs -0 -n1 grep` and `flock
<file> go test` working.

Replaying this box's refusal logs gives the same result on this branch as on main, row for row
(258 refusals).

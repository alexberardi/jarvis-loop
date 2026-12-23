# Runbook: the dev box runner

Since 2026-12-18 the dev box's `loop-runner` (name `devbox`: triage, build, review, land, plan,
orchestrate) is a systemd user service claiming from loopd on fly (`loopd_url` in
`~/.config/jarvis-loop/runner.json`). The Mac mini's (`mini`, macOS items) is a LaunchAgent:
[mac-runner.md](mac-runner.md).

`~/.config/systemd/user/loop-runner.service`:

```ini
[Unit]
Description=jarvis-loop runner (devbox) claiming work from loopd on fly
After=network-online.target

[Service]
# A login, interactive shell: the runner and its agents need the same PATH and tool setup (mise,
# gh, go, the Android SDK) as a terminal. Exit 75 is a drain for an upgrade: start the new binary.
ExecStart=/bin/bash -lic 'exec %h/.local/bin/loop-runner --config %h/.config/jarvis-loop/runner.json'
Restart=on-failure
RestartSec=15

[Install]
WantedBy=default.target
```

| What | Command |
|---|---|
| Status, log | `systemctl --user status loop-runner`, `journalctl --user -u loop-runner -f` |
| After editing `runner.json` | `loop-runner reload` |
| Upgrade | automatic: once loopd runs a newer main, the runner builds it into `~/.local/bin` (old binaries kept as `<name>.prev`), drains, and rolls back if the new build fails to start twice ([decision](../decisions/2026-12-23-loop-deploys-itself.md)). By hand still works: build `./cmd/loop-runner`, `./cmd/loop-guard`, `./cmd/loop-harness` from main into `~/.local/bin`, then `loop-runner drain`: it exits 75 once its runs end and systemd starts the new binary |
| Stop | `systemctl --user stop loop-runner` (ends live runs; their leases expire and the items go back) |

The user's systemd instance runs while they are logged in (linger is off), which on the dev box is
always: the desktop session stays up.

## Host requirement: unprivileged user namespaces for bubblewrap

Claude Code runs each of an agent's Bash commands under bubblewrap, which makes a nested user
namespace. Ubuntu 24.04+ ships the AppArmor profile `bwrap-userns-restrict`, whose `unpriv_bwrap`
child profile denies every capability: every sandboxed command then fails, `true` included, with
`apply-seccomp: write /proc/self/setgroups ... Permission denied` (#3). The dev box's fix (2026-12-19):
disable that profile and load `/etc/apparmor.d/bwrap` with `flags=(unconfined)` and `userns` for
`/usr/bin/bwrap`; `kernel.apparmor_restrict_unprivileged_userns` stays 1. Until the sandbox works
the runner claims no triage, build, review, plan or orchestrate work (land and regression still
run), re-checks hourly and logs `agent sandbox broken` once (`agent sandbox works again` when
fixed).

## Host requirement: a complete Python for venv setups

A repo whose setup makes a venv (`<python> -m venv .venv`) needs that python to import `venv` and
`ensurepip`. A partial mise install (#6: python 3.11.16 without `lib/python3.11/venv`) fails each of
those repos' setups. The runner checks each such python hourly and claims none of its repos' work
until the python is fixed. It logs `python toolchain broken (<python>)` once, and
`python toolchain works again (<python>)` when fixed. Fix: `mise install --force python@<version>`.

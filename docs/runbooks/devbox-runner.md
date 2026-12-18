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
| Upgrade | build `./cmd/loop-runner`, `./cmd/loop-guard`, `./cmd/loop-harness` from main into `~/.local/bin`, then `loop-runner drain`: it exits 75 once its runs end and systemd starts the new binary |
| Stop | `systemctl --user stop loop-runner` (ends live runs; their leases expire and the items go back) |

The user's systemd instance runs while they are logged in (linger is off), which on the dev box is
always: the desktop session stays up.

# Opening the orchestrator window

The orchestrator is a Claude Code session in this directory. It runs on the dev box, and you drive
it from the Claude app or claude.ai/code through Remote Control
([docs](https://code.claude.com/docs/en/remote-control)). Its instructions are in
[CLAUDE.md](CLAUDE.md), and the design is section 1 of
[docs/phases/10-goals.md](../docs/phases/10-goals.md).

## Start it, once per boot

```sh
set -a; . ~/.config/jarvis-loop/cli.env; set +a; cd ~/jarvis/jarvis-loop/orchestrator && screen -S loop-orchestrator claude remote-control --name "Jarvis loop" --permission-mode auto
```

- **`--permission-mode auto`:** without it, each command the session runs (`loop brief`, a git
  read, `gh pr view`) waits for you to allow it. In auto mode, a check reviews each tool call
  instead: reads and loop commands go through, and risky actions are still stopped. The mode
  applies to sessions started after Remote Control starts, so restart it (Ctrl-c in the screen)
  to change the mode. [.claude/settings.json](.claude/settings.json) also sets auto as the
  default and allows `loop`, read-only `gh`/`git` and file reads outright, so they never ask.
- **The `cli.env` part** puts `LOOP_URL` and `LOOP_TOKEN` in the server's environment, which its
  sessions inherit, so `loop` runs as a plain command that the allow rule matches.

- **The first run asks two y/n questions:** whether to enable Remote Control, and whether to trust
  this directory. Answer them, then detach with Ctrl-a d, and it keeps running. Reattach with
  `screen -r loop-orchestrator`. (The dev box has `screen`, not `tmux`.)
- **To reconnect after a restart,** with the conversations from the last 4 hours, add `--continue` (keep `--permission-mode auto`).
- **If the network drops for more than about 10 minutes,** the server exits, so start it again.

## Use it

1. Open the Claude app, tap **Code**, and pick **Jarvis loop**. Or open it at claude.ai/code.
2. Say "brief" or "what needs me?". It runs `loop brief` and takes you through it one question at a
   time.

## Get pinged

In a session, run `/config` and turn on **Push when actions required** and **Push when Claude
decides**. The app must be signed in to the same account, with notifications allowed. Pushes are
skipped while you are typing at the terminal itself.

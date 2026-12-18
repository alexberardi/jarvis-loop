# Opening the orchestrator window

The orchestrator is a Claude Code session in this directory. It runs on the dev box, and you drive
it from the Claude app or claude.ai/code through Remote Control
([docs](https://code.claude.com/docs/en/remote-control)). Its instructions are in
[CLAUDE.md](CLAUDE.md), and the design is section 1 of
[docs/phases/10-goals.md](../docs/phases/10-goals.md).

## Start it, once per boot

```sh
tmux new -d -s loop-orchestrator -c ~/jarvis/jarvis-loop/orchestrator \
  'claude remote-control --name "Jarvis loop"'
```

- **The first run asks two y/n questions:** whether to enable Remote Control, and whether to trust
  this directory. Answer them at the keyboard with `tmux attach -t loop-orchestrator`, then detach
  with Ctrl-b d.
- **To reconnect after a restart,** with the conversations from the last 4 hours, use
  `claude remote-control --continue` in place of the command above.
- **If the network drops for more than about 10 minutes,** the server exits, so start it again.

## Use it

1. Open the Claude app, tap **Code**, and pick **Jarvis loop**. Or open it at claude.ai/code.
2. Say "brief" or "what needs me?". It runs `loop brief` and takes you through it one question at a
   time.

## Get pinged

In a session, run `/config` and turn on **Push when actions required** and **Push when Claude
decides**. The app must be signed in to the same account, with notifications allowed. Pushes are
skipped while you are typing at the terminal itself.

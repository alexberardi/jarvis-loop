# Slack back next to the orchestrator window

2026-12-22. Amends D2 of [phase 10](../phases/10-goals.md).

## Decision

The loop's Slack bot is on again on fly: item threads, buttons (approve, answer, hold, ...),
notifications and the digest in #loop and #loop-digest. The orchestrator window (Remote Control in
the Claude app) stays the place to talk to the loop. The separate @orchestrator Slack app stays
off, so there is one orchestrator to talk to. *Superseded 2026-12-22: the @orchestrator app is on
again, two-way ([decision](2026-12-22-orchestrator-slack-on.md)).*

## Why

The user, 2026-12-22: "I like having the orchestrator available in my Claude app but slack was
pretty awesome for the buttons, notifications, etc." The window gave conversation but no pushes
and no one-tap actions; Slack gave both. Phase 10 retired the threads because they did not say
what to do next; the window now answers that, so the two cover each other.

## How

- fly secret `LOOP_SLACK_ENV` holds the bot's two tokens (the dev box's
  `~/.config/jarvis-harness/slack.env`); `LOOP_ORCHESTRATOR_SLACK_ENV` stays unset.
  *Superseded 2026-12-22: it is set ([decision](2026-12-22-orchestrator-slack-on.md)).*
- `fly.toml` passes `--slack-workspace` so the board links to item threads.
- The `fly.toml` flag needs a `fly deploy`; the secret alone only restarts the machine.
- To turn Slack off again: `fly secrets unset LOOP_SLACK_ENV --app jarvis-loopd`.

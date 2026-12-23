# The @orchestrator Slack app is on again

2026-12-22. Supersedes "The separate @orchestrator Slack app stays off" in
[Slack back next to the orchestrator window](2026-12-22-slack-back-next-to-the-window.md), and
amends D2 of [phase 10](../phases/10-goals.md).

## Decision

The @orchestrator Slack app is on again, and it is two-way: the user can DM it, or mention it in
#loop, #loop-digest and #plan, and it answers there. The orchestrator window (Remote Control in the
Claude app) stays as well; the loop's Slack bot keeps its threads, buttons and notifications.

## Why

The user, 2026-12-22: "maybe we open a chat in slack and allow the orchestrator to discuss with me
directly so it can unblock things… it should be two way. i should be able to ping it and say what's
the status on #…, what is going on? what do you need from me?"

## How

- fly secret `LOOP_ORCHESTRATOR_SLACK_ENV` holds the app's two tokens (the dev box's
  `~/.config/jarvis-harness/orchestrator-slack.env`, see
  [the manifest](../slack/orchestrator-manifest.yml)). It goes in through `fly secrets import` on
  stdin, so the tokens stay out of argv
  ([runbook, step 3](../runbooks/loopd-on-fly.md#3-set-the-secrets)).
- Check: `fly logs` shows `slack orchestrator on … #loop, #loop-digest, #plan, DMs`.
- To turn it off again: `fly secrets unset LOOP_ORCHESTRATOR_SLACK_ENV --app jarvis-loopd`.

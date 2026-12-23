# Automated QA after merge, with an MP4 on the ticket (2026-12-23)

**Asked:** "we need to set up automated QA for any ticket that doesn't require my interaction" and
"i'd like basically everything to be automated and then we can post an mp4 on the ticket of the
qa". Later the same day: jarvis-server items may be checked on staging (which runs every merged
main) rather than a fresh sandbox, and staging's model (prod's) may be used, one QA run at a time
per item.

This is the post-merge half of phase 10's verify (section 3, D3, D9, D12): the same agent, brief
and recording, run on the merged commit. Pre-merge verify (piece 4) reuses it.

## Decision

- **QA is a claimable run.** A merged item in qa (not awaiting a deploy) is claimed as a QA run,
  stage `qa`, by a runner whose config names the `qa` stage and has the item's resources (the
  emulator for mobile, macos). It leases, heartbeats, counts against the active agents and claude's
  pace like any agent run, one run per item at a time. Runners without `qa` in their stages never
  get it, so turning it on or off is a runner config change.
- **Attempts.** Each claim is an attempt (counted at the claim, so an expired or overtime run
  counts). After `MaxQAAttempts` (2) runs without a verdict the item is the orchestrator's first
  (one more run, or an escalation), and the user's only after that
  ([qa-agent-first](2026-12-23-qa-agent-first.md)). A usage limit or the user's stop gives the attempt back. An overtime
  QA run is a failed attempt, never needs_you.
- **The QA agent** (`skills/qa`, Opus like build) starts fresh in a detached checkout of the merge
  commit. It gets the ask, the merged diff and the goal's scenarios (`GET /goals/{feature}`, when
  the item's feature has one; absent until goals land), never the builder's summary, the PR body
  or the review. It drives the product through `loop-harness` (the dev-box sandbox with the dev
  model, or staging), and records **one MP4 of the whole check** with a caption per step:
  Playwright video → ffmpeg H.264 for web; for mobile, jarvis-server's e2e lane (the mobile repo's
  harness, route A of 2026-10-23-emulator-claims) on an emulator of the run's own, recorded by the
  Maestro flow's `startRecording` (`adb` stays the harness scripts'); the harness's own tools for
  node/desktop. A change with no screen hands in
  the harness or test output instead; an MP4 is optional there.
- **Staging as a target.** `qa_target` in the runner's config, per repo: `{"kind": "staging",
  "url_env": "…", "env_file": "…", "version_path": "/health"}`; unset means the sandbox. The env
  file (URL and test logins) is read only by harness commands (`LOOP_QA_ENV_FILE`), is a secret to
  the agent's own tools, and never goes in argv. A harness command could still print it, so the
  runner takes its values (6+ characters) out of harness output and logs, text evidence and the
  verdict's fields. The agent first confirms staging
  runs a build containing the merge (polls for up to 20 minutes), else falls back to the sandbox and
  says so. On staging it never reseeds or deletes data, and names what it creates `qa-<item>-…` and
  removes it.
- **Verdicts**, validated by the runner and again by loopd (`pipeline.ApplyQA`):
  - `verified` → done, with evidence (required) and a one-line summary;
  - `reopen` → the existing reopen path: a P2 follow-up whose ask names the failing step and points
    at this item's evidence; this item done as failed;
  - `needs_user` → stays in qa for the user, only with a category from `physical_device`, `by_ear`,
    `real_account`, `payment`, `judgement`, and a reason. Anything else is refused. The user's
    Verified and Reopen keep working on every qa item.
- **The MP4 on the ticket.** MP4 evidence may be up to 60 MB (`store.MaxVideoBytes`; the rest stays
  at 20 MB). The board's item page plays it (`<video controls>`, `media-src 'self'` in the item
  page's CSP; the evidence itself is served inline, sandboxed). The thread gets one line: "QA
  verified by agent: <summary> — video: <board link>", with the link only when loopd's link base
  (`--slack-link`, e.g. https://loop.jarvisautomation.io) is set. Reopen, needs_user and a run that
  gave up get their own lines; needs_user and gave-up mention the user with the Verified and Reopen
  buttons. Since [qa-agent-first](2026-12-23-qa-agent-first.md) the merge line never pings, gave-up
  and unclaimed go to the orchestrator first, and the user is pinged only after its one retry.
- **Retention (D12).** loopd's minute tick deletes MP4 files older than 20 days; their rows stay
  (marked expired on the board), so evidence numbers are never reused.

## Not done here

- A mobile repo without a harness: its QA run fails fast in prepare and falls to the user after two
  attempts (since #41, the orchestrator's before the user's). The flow-recorded video is untested end to end; a `--record` option on jarvis-server's
  `scripts/e2e mobile` (screenrecord around each flow, kept on a pass) would make it independent of
  the flow.
- Scenario-to-test (the QA run adding its check to the repo's suite) is pre-merge verify's job
  (piece 4); a post-merge run has no branch to add it to.

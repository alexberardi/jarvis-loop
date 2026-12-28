# The staging-journey regression suite (#251, piece 3 of #248)

jarvis-server's `scripts/e2e journey` lane (#250) plays a household's first hour on a fresh install
(the wizard, a paired agent, Calendar and Email from the Pantry, and real Google once the test
account's consent exists: [decision](2026-12-28-google-journey-consent.md)). This makes it a
regression suite the loop runs and listens to.

## Decision

- **The suite** is `staging-journey` (`pipeline.SuiteJourney`): `regression staging-journey` by
  hand (Slack, the board), or queued by loopd itself. It is not part of `all`, and needs no runner
  resource (Playwright, no emulator). The runner runs `scripts/e2e journey --name loop-reg-<id>`:
  the lane refuses a `--name` holding "staging" (never a staging household), and the runner's
  names never do.
- **The env file.** The runner's `regression.google_env` (default
  `~/.config/jarvis-loop/google-journey.env`, the file `loop google-consent` writes) is passed by
  path as `E2E_GOOGLE_ENV`. It is in `Config.Secrets`/`Protected` (closed to agents' tools) and in
  every fence's mask; only the journey run's fence shows that one file, read-only, through the mask
  (`fenceOpts.Readable`: a bwrap bind after the masks, an SBPL `allow file-read*` literal after
  them). Its values are taken out of the run's log, its activity notes, report.md, report.json and
  the reported tests, as `qaredact.go` does for a QA run's staging env file. Screenshots and videos
  are left as they are (the lane's own `tools/journeyseed` scans its files for the token). When the
  file is missing the run goes ahead and the lane reports the Google steps as skipped.
- **Auto-queue.** A merge whose changed paths match `pipeline.JourneyRules` (written as hold rules
  are, per repo) queues one run, via auto, once the newest such merge since the last journey run's
  claim is `AutoRegressionSettle` (20 min) old, while a regression runner is seen, and after any
  e2e-proof run (one run at a time). Merges older than 7 days do not count (the first run after
  this ships). The rules cover, in jarvis-server: setup (`web/admin/src/components/{setup,wizard}`,
  `internal/agent/firstrun`, pairing), add-ons (the add-ons page and components, packages, the
  Pantry store, test installs), sign-ins (account sign-ins, connectors and their OAuth,
  `internal/modules/auth`, the accounts and connectors components and page), settings (the
  settings components, `internal/platform/settings`, `internal/agent/settings`, the `*settings*`
  files of `internal/modules/cc`) and the journey itself (`e2e/web/journey`, `tools/journeyseed`);
  and all of jarvis-cmd-calendar and jarvis-cmd-email, the add-ons it installs.
- **The qa-ping gate.** A qa item whose merge is covered does not ping the user (the `<@user>` of
  QA's needs-user, gave-up and unclaimed lines) until a staging-journey run claimed after the merge
  passed: the line is posted without the ping, saying why. A red run keeps holding it. The first
  green run posts the ping (`journey_cleared`, with the buttons). The QA agent's own run is not held.
  A run whose Google steps were skipped (no env file yet) still counts as green.
- **A red run is one item** (P1, in jarvis-server, its failures in the ask), filed by loopd in the
  run's result; while it is open, later red runs name it (`filed_existing`) instead of filing more.
  The per-test 'File it' button stays for the other suites and still works here.
- **The one-time ask.** The first journey run that finds no env file records
  `journey_consent_asked` (once ever) and pings the user in #loop to run
  `loop google-consent --client FILE` by hand for `jarvisautomationtest@gmail.com`, with a Desktop
  OAuth client whose project has the Calendar and Gmail APIs on. No password anywhere.

# The setup journey's Google consent: once, by hand, refresh token only (#248)

The setup journey (#248) runs a fresh jarvisd and a paired agent on the runner box per run (the
user's call (A), 12-28: a new jarvis-server `scripts/e2e journey` lane built from main, talking to
real Google; never the user's staging household). It needs a Google sign-in for the throwaway test
account `jarvisautomationtest@gmail.com` without anyone storing or typing its password.

## Decision

- `loop google-consent --client FILE` does the one-time consent. It prints a consent URL (offline
  access, `prompt=consent`, `login_hint` the test account, PKCE S256, a random state). The user
  opens it and signs in **by hand**. The browser comes back to a loopback listener, or the user
  pastes the address it landed on (or the bare code) when the browser is on another machine.
- It refuses the token unless Gmail's profile says the account is the test account, so a token for
  the user's own account, signed in by mistake, is never kept. It also refuses a foreign state, a
  denied consent and a response without a refresh token.
- It keeps only the refresh token and the OAuth client it belongs to:
  `GOOGLE_JOURNEY_ACCOUNT`, `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_REFRESH_TOKEN` in
  `~/.config/jarvis-loop/google-journey.env`, mode 0600, written atomically. That directory is
  already closed to agents' tools and commands (`Config.Secrets`/`Protected`). The token is never
  printed. No password, no automated sign-in, no CAPTCHA work.
- Default scopes are `calendar.events` (seed and read the known events), `gmail.readonly` (read
  mail, and the account check) and `gmail.insert` (seed the known message). `--scope` replaces them
  if the lane needs others. A changed scope set means running the consent again.
- The client is a **Desktop app** OAuth client in a Google Cloud project with the Calendar and
  Gmail APIs enabled. Its consent screen must be published ("In production"; unverified is fine
  for one test user). A "Testing" app's refresh tokens expire after 7 days.

## Not in this change (filed as loop items after #248: #250, #251)

- #250, jarvis-server: the `scripts/e2e journey` lane (fresh install and first run, pair an agent,
  install Calendar and Email from the Pantry, seed the token from this file, set/Clear/uninstall/
  reinstall with values and secrets gone, seed `loop-journey-…` events and a known mail, chat
  calendar today/tomorrow and "check my email" against real Google, no repeated failing tool call).
- #251, jarvis-loop: the `staging-journey` regression suite that runs that lane with this env file
  (redacting its values from the run's output and evidence, as `qaredact.go` does for staging), the
  auto-queue after merges touching setup, add-ons, sign-ins or settings, the gate on the user's qa
  ping, filing a red run as a loop item, and asking the user for the one-time consent.

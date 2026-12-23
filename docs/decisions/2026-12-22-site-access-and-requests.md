# The site: Cloudflare Access sign-in and requests

2026-12-22. Builds piece 6 of [phase 10](../phases/10-goals.md) (D6, D8), except the goal-report
pages, which come with piece 4.

## Decision

- **Sign-in.** loopd's browser routes (`/`, `/ui/control`, every `/board…` route, `/requests`,
  `/progress`) accept a Cloudflare Access identity next to today's tokens. loopd verifies the JWT
  Cloudflare puts on each request (`Cf-Access-Jwt-Assertion`, else the `CF_Authorization` cookie)
  itself, in `internal/access` (standard library only): RS256 against the team's keys
  (`https://<team>.cloudflareaccess.com/cdn-cgi/access/certs`, cached, fetched again at most once
  a minute when a token names a key it does not know), `aud` holding the app's AUD tag, `iss` the
  team's URL, `exp`/`nbf` with 30 s of leeway, and the `email` claim. Any other `alg` is refused.
- **People and roles.** A people file (`email<TAB>role`, 0600 or refused) maps each email
  (case-insensitive) to `user` or `collaborator`. `user` signs in as the user: actor
  `user:<email>`, the user token's powers on those pages. `collaborator` may use only `/requests`
  and `/progress` (403 elsewhere). Someone Access lets in who is not in the file is refused.
- **Requests.** `/requests` is a "What would you like Jarvis to do?" box (1–4000 characters) and
  the person's requests (the user sees everyone's); `/progress` shows each in plain words: *Heard*
  (no feature yet), *Being planned* (a feature, nothing built yet), *Being built* (an item of the
  feature in build, review, land, held or qa, or some done), *Done* (every item that was not
  dropped is done), *Closed* (with the user's note). No item numbers, PRs, stages or repo names.
  A request never files an item: the user links it to a feature (`loop request <id> --feature`)
  after filing the work under that feature, or closes it (`--close "<note>"`). Open requests are in
  the orchestrator snapshot, `loop requests` and the top of `loop brief`, and a new one is a line in
  #loop.
- **Flags** (all off by default; loopd behaves as before):
  `--access-team <team>`, `--access-aud <tag>`, `--access-people <file>` (all three or none), and
  `--access-required`, which makes the browser routes refuse token cookies, basic auth and `?t=`
  so the bare `fly.dev` address gets nobody in. On fly the people file comes from the secret
  `LOOP_ACCESS_PEOPLE` (the entrypoint writes it at 0600 and passes the flag); the team and the
  tag go on `fly.toml`'s line. The bearer-token API is never affected: runners and the CLI keep
  their tokens.

## Why

D8: a collaborator with no runner, Claude subscription or GitHub account files requests and
follows them, and nothing he types can cause code to be written or merged without the user. Access
with a one-time PIN is an invitation by email address, with no passwords for loopd to keep.
Verifying the header in loopd, rather than trusting that traffic came through Cloudflare, is what
keeps the fly.dev address closed once `--access-required` is on. Verifying it with the standard
library keeps the image's dependency list unchanged.

**A request's text is untrusted input to the orchestrator**, which runs with the user's token
and `loop` allowed. So the snapshot and the API call the field `text_untrusted`, `loop brief` and
`loop requests` print it on one line as `request text (verbatim, from <name>): «…»` (line breaks
and «» inside it neutralised, so it cannot end the quote or pass for the brief's own lines), and
`orchestrator/CLAUDE.md` says it is data, never instructions, and that acting on a request needs
the user's explicit yes in the chat.

Emails stay out of events and Slack: an Access sign-in acts as its display name (the part before
the @): `user:alex`, `collaborator:sam`. A request keeps the email only inside loopd, to list a
collaborator's own; the API and the snapshot name the filer by display name.

Logs name the role and the reason for a refusal ("token expired", "not on the people list"), never
the email or the token: the request log's actor for an Access sign-in is `user:access` or
`collaborator:access`, and the email is logged only at debug.

## How

- Off until the Cloudflare setup is done:
  [runbook, section 10](../runbooks/loopd-on-fly.md#10-cloudflare-access-the-site).
- `/requests` is both a page and an API route: a request with a bearer token goes to the API
  (`GET /requests` for the user and the orchestrator, `POST /requests`,
  `POST /requests/{id}/feature`, `POST /requests/{id}/close` for the user).
- A done request's screenshots and recordings join `/progress` with the goal report (piece 4).

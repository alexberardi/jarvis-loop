# The orchestrator remembers the conversation and acts on a yes (#30)

2026-12-23. The user asked the orchestrator in a DM what was wrong with #28, got a recommendation,
replied "okay, are you going to do that?", and the next turn said it could not see what it said
earlier: the session rotates daily (or is lost), and a message turn carried only its own message.

- **The conversation comes from loopd, not the session.** Both sides are already events
  (`orchestrator.message`, `orchestrator.reply`). `store.OrchConversation` reads them back: a
  thread's messages and replies (the last 50), or for a DM message outside a thread the DM's last
  20 of the last 24 hours. The snapshot has one `conversations` entry per message trigger, and the
  turn's brief points at it. No per-thread session resume and no Slack history calls (no new
  scopes, and it survives the daily rotation and lost sessions).
- **A yes acts now: `for_user`.** A new result action calls one of the user's loopd routes with
  `X-Loop-On-Behalf` naming the approver's message (the route list, the 10-minute window and
  the once-per-action check are loopd's, unchanged: `internal/api/onbehalf.go`). The runner sends
  it only for an approver message among the turn's own triggers, and requires a path (never a
  host). Approvals and trusted-file OKs stay on their buttons; loopd refuses them as before. This
  builds the follow-up the standup decision (2026-10-18) left open.
- **The reply lists each call and its result.** The model writes its reply before the calls run,
  so the runner adds one line per `for_user` call (`` `POST /items/1/drop`: done `` or
  `refused (…)`) to the next reply in that message's channel.
- **User-asked adds are the user's.** An add the approver asked for goes as `for_user`
  `POST /items`: its actor is the approver, via the orchestrator (a test pins it). The add cap
  this item first had to step around is gone (#33, `2026-12-23-no-add-cap.md`).

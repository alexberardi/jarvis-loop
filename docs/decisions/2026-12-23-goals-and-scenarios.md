# Goals and acceptance scenarios (phase 10 piece 3, 2026-12-23)

[Phase 10](../phases/10-goals.md) section 2, D5: a goal is a feature plus the scenarios that say
when it is done. The planning agents draft them; the user approves them once, in the window; after
that only the user changes them.

## Decision

- **Store.** One goal per feature (`goals`, migration 0045): title, status (`drafting`,
  `awaiting_approval`, `approved`, `done`, `dropped`), the plan that drafted it, created/updated/
  approved timestamps, `approved_by`, and the ordered scenarios as one JSON column (each: title,
  actors, steps, expect, surface `web | mobile | node | voice | manual`). The list is small and
  always rewritten whole, so a row per scenario bought nothing.
- **Drafting.** A plan turn's result may carry `scenarios` (either persona; the briefs ask for them
  with the blueprint). The runner checks them (`pipeline.CheckDraft`: 1–20, every field, a known
  surface, never `manual`) and loopd checks again; a bad list fails the turn with the reason, like a
  bad blueprint. The plan's feature is `FeatureSlug(title)`, the same name its items carry. No goal
  yet → one in `awaiting_approval`; a goal not approved yet → the new list replaces the old one.
- **The lock is in the store.** `pipeline.ApplyGoalDraft` refuses a draft for an approved, done or
  dropped goal (`goal_locked`), so the turn fails and the list is unchanged. Every other change
  (approve, edit, add, remove, drop) goes through `store/goalauth.go`'s `goalUser`: the actor must
  be the user's token (`user:`) and not the orchestrator acting for the user (`WithVia`). Runner,
  orchestrator, Slack and loopd actors are refused there whatever route reached it. The API
  routes are user-only too and are not in `onBehalfRoutes`;
  `TestApprovalAndControlRoutesAreTheUsers` pins both.
- **Manual is the user's at approval only.** `loop goal <f> --approve --manual 2,5` is the one way a
  scenario becomes manual. Drafts, `--add` and `--edit --surface manual` are refused; an edit of a
  manual scenario's text keeps it manual, a surface change ends it.
- **Where it shows.** `loop brief` opens with GOALS AWAITING YOUR APPROVAL (with `loop goal
  <feature>`) and lists the other goals' items done/total; the orchestrator snapshot has `goals`;
  the window's CLAUDE.md says to present the list and approve only on the user's yes; `/board` has
  a Goals panel with each goal's scenarios and items; an item's page shows its goal; #loop gets one
  line when a goal reaches `awaiting_approval`. Build and review runs of an item in the feature get
  the scenarios in `.loop/context/goal.md` and a line in the brief (read-only, the target).
- **Scenario text is data.** Agents write it, so the CLI and brief print each field on one line
  inside «» (`asData`), and the board escapes it as HTML.

## Trade-offs

- **Not on the hold list.** Like plan approvals (2026-10-18-narrow-loop-holds), approving a goal
  merges nothing: the items still pass every gate. The permission check sits in its own file
  (`store/goalauth.go`) so it can be added to the `approval` rule later without moving code;
  the route pins are in CI meanwhile. Piece 4 makes the scenarios what verify checks, which is
  the moment to reconsider.
- **`done` is unused** until the goal check (piece 7). `/progress` does not show the goal yet.
- **A redraft before approval** replaces the list without a second #loop line; the brief shows the
  current count.

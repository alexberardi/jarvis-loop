# #plan specs features the way the user does in the window

Date: 2026-12-22 (item #27).

## Context

The user wants to spec ideas in Slack (`#plan`) instead of a Claude session and have them land on
the board as a fully planned feature. The model is how features are specced in the window today:
jarvis-server's `docs/autonomy/SKILLS-AND-MCP-SERVER.md` and its decision record (PR #940). There,
one question is decided at a time (S1…S7, M1…M5), each with a recommendation, every answer goes in
a `# | Question | Decision` table in the user's words, and the spec and its decisions are committed
to the repo. The product agent asked "the one or two questions that matter most", kept no table,
and once proposed building what already existed (chat images, password sign-ins).

## Decision

1. **The product skill** (`skills/product/SKILL.md`) asks one numbered question per reply
   (context, its recommendation first, the alternatives a line each), checks the product (source
   on main, `docs/STATUS.md`, specs, `docs/decisions/`) before proposing anything and says what
   exists, and keeps a **Decisions** section in the brief. "You decide" records its recommendation,
   marked `(agent's call, deferred)`. The brief is rewritten every turn that records a decision, so
   the plan page (which renders the latest version, tables included) is the running table. No new
   document kind.
2. **The spec reaches the repo through a loop item, not from planning.** Planning cannot commit or
   push (the guard refuses it, by design). Approving a brief makes loopd file a docs item in the
   plan's first repo (`pipeline.SpecDocsItem`, piece 0), whose build reads the approved brief from
   `.loop/context/brief.md` and adds it as the spec doc plus a `docs/decisions/<local date>-<slug>.md`
   file (the user's day, `America/New_York`). It goes through triage, build, review and land like any
   item; the blueprint does not wait on it; the plan is done only once it is settled too.
3. **Links.** The split message links each piece to its board page, and loopd on fly runs with
   `--slack-link https://loop.jarvisautomation.io` (the site), which it lacked: without it the live
   bot showed `loop show N` instead of every link. The bot's clipped-text links now go to
   `/board/items/N` (the page) rather than `/items/N` (the bearer-token API).

## Not done

The product agent's real behaviour (one question, no proposals for what exists) is prompt-only and
is judged by the user on a real plan; the sandbox scripts the agent's words.

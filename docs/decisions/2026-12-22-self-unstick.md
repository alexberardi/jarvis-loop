# Self-unstick: the orchestrator applies its own stall fixes; a 2-hour watchdog

Item #25, 2026-12-22. #14 sat 9 hours in build because triage asked for emulator + macos and no
runner has both. The orchestrator saw it, recommended `loop resources 14 emulator`, and waited for
the user; #11 waited behind it. #12 and #20 went to the user for a red main the same way.

## Decision

1. **Three fixes the orchestrator applies itself**, each checked by loopd so it stays narrow
   (`internal/pipeline/unstick.go`), recorded with `data.unstuck`, and said in the item's thread
   as `Unstuck: <what> — <reason>.`:
   - `resources`: only on an item no live runner offers (unservable); only drops resources, never
     adds one; a runner seen in the last day must offer the new list.
   - `keep`: only on the keep, change or drop question an item asks when a dependency or a
     waited-on PR was closed; optionally re-linked after an open replacement. (A done dependency
     already releases the item, and a closed one is already unlinked by loopd; the question was
     the remaining stall.)
   - `rebuild`: only on a needs_you item whose question is a verify failure or a red CI, with a
     cause `red_main` or `runner_setup`, once per item per head.
   An expired lease already goes back to its queue by itself (scenario 98-outage-lease-expires), so
   it needs no action.
2. **The unservable flag triggers a turn** (`unservable`), so the orchestrator looks at once rather
   than at the next sweep.
3. **The watchdog**: an open item with no event for 2 hours (`pipeline.UnmovedAfter`; the
   orchestrator's own bookkeeping, refusals and the stuck/unmoved notes do not count as moves)
   gets one `unmoved` event and one orchestrator look per stall. Left out: a stopped loop, an item a
   run holds or that is parked, a qa item awaiting a person, and an item waiting on an open item or
   PR (its blocker is judged instead). The orchestrator fixes it or escalates once with the cause
   and the exact fix; that escalation is the user's one ping.
4. **"unmoved for Nh"** on the board's card and in `loop brief` (on the item's line, or in an
   UNMOVED section), from the same judgment.

Product decisions, held-merge approvals, drops and the agent count stay the user's.

## Why this shape

Each fix is the user's own command in the cases the orchestrator kept recommending, limited so
that it cannot widen what an item needs, skip a question that is a product call, or rebuild the
same head twice. The ping is the orchestrator's escalation rather than a loopd message, so it
carries a cause and a fix instead of "stuck".

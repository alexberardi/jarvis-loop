# Video review of done tickets: today and the last two weeks

**Status:** specified, not built (plan P1; decisions: [2026-12-23](../decisions/2026-12-23-let-s-scope-out-a-new-loop-feature-for-all-ticke.md)).

## 1. Goal
"For all tickets moved to done that day, I'd like to be able to somehow easily review the mp4
attached to them to verify they are what I expected." One place, one sitting, every video from the
day, and a way to say "yes, that's it" or "no, that's wrong" for each.

## 2. Who and when
The user, once a day (likely evening or next morning), probably from the phone, going through what
the loop finished that day; and, after missing a day or two, catching up on those days.

## 3. Success criteria
- From one board link, the user sees every item that went to done today that has an MP4, and plays
  each without opening item pages one by one.
- A day is midnight to midnight, New York time; work finished overnight is on the next day.
- A calendar view covers the last 14 days, each day showing just the number of items done that
  day; tapping a day opens the same review for that day, so a missed day or two can be caught up.
- Under each video, "As expected" marks the item reviewed by the user (and verified, if it was
  not yet); the mark shows on the page and on the item.
- "Not what I expected" asks for a sentence, marks the item failed and files a P2 follow-up linked
  to it and its video, the same as Reopen does for a qa item today.
- After either button the item shows its mark on the day's page and the page moves to the next
  video.
- Every item done that day is on the page: items with a video first, then a compact list of the
  rest, each tagged "no video" with why (test output only, video expired, or no QA run).
- The 09:00 standup in `#loop-digest` has one line, "Yesterday: N done, M with video: <review
  link>", linking to yesterday's review page; no line when nothing was done yesterday.

## 4. Out of scope
- Changing how QA records the MP4 (skills/qa, the harness).
- Stitching videos into one reel or editing them.
- Per-day review progress or thumbnails on the calendar (just the count, per M2).
- A separate Slack message or channel for the review (the standup line only, per M3).
- Days older than 14, and the mobile app (the board page works on the phone's browser).

## 5. What exists (jarvis-loop, origin/main)
- QA runs record one MP4 of the whole check and attach it as evidence on the item:
  `docs/decisions/2026-12-23-automated-qa.md`, `internal/store/evidence.go` (60 MB cap, video/mp4).
- The board's item page already plays it inline (`<video controls>`):
  `GET /board/items/{id}` and `/board/items/{id}/evidence/{n}` in `internal/web/board.go`.
- QA posts "QA verified by agent: <summary> — video: <board link>" in the item's thread.
- Videos are deleted after 20 days (`store.VideoRetention`); rows stay, marked expired.
- The Done column has a Verified filter and each done item has a verification status
  (`items.verify`: unproven, verified, failed, needs-you…): `docs/decisions/2026-10-18-done-proofs.md`.
- User Verified / Reopen actions exist on qa items (Slack buttons).
- A 09:00 standup and a 4-hourly digest post in `#loop-digest`.
- Nothing today lists "done today, with video" in one place.
- Items have no "done at" column; the time an item reached done is in its transition events. Events
  are not pruned (no `DELETE FROM events` outside tests), so 14 days back is available.
- Day boundaries elsewhere use America/New_York (the digest and standup, `internal/slack/bot.go`).
- A reopen files a P2 follow-up item (`pipeline.ReopenPriority`, `NewReopen`) linked by
  `reopen_of`, with the user's words as its ask.
- The 09:00 standup in `#loop-digest` is built by `standupText` (`internal/slack/standup.go`).
- The user's Verified already works on a done item that is not yet verified
  (`pipeline.ApplyVerified`), but Reopen only works on a qa item (`pipeline.ApplyReopen`: "item is
  done, not qa"). Most videos come from agent-verified QA, so those items are already `verified`:
  "As expected" on them needs its own mark, and "Reopen" on a done item needs extending.

## 6. Decisions
| # | Question | Decision |
|---|---|---|
| S1 | Where does the review happen? | A board page: "today view and calendar view where I can view up to two weeks? Just in case I miss a day or two" |
| S2 | Which items appear on a day? | Every item done that day, videos first, the rest listed below tagged "no video" with why: "Your recommendation works" |
| S3 | What counts as "that day"? | Midnight to midnight, New York time, like the digest: "Midnight to midnight is fine" |
| M1 | What do the two buttons do? | "As expected" adds a "reviewed by you" mark (and verifies an unverified item); "Not what I expected" takes a sentence, marks the item failed and files the P2 follow-up, extending Reopen to done items: "Recommendation works" |
| M2 | What does the calendar show per day? | The number of items done that day: "Just the number is fine" |
| M3 | Does the loop point the user to the page? | One line in the 09:00 standup, "Yesterday: N done, M with video: <review link>", none when nothing was done: "that's fine" |

## 7. Open questions
None.

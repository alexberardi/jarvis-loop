# Video review of done items: today and the last 14 days

2026-12-23 · plan P1 (items #47, #48, #49 and the standup line after them).

## Asked

"For all tickets moved to done that day, I'd like to be able to somehow easily review the mp4
attached to them to verify they are what I expected." One place, one sitting, every video from the
day, and a way to say "yes, that's it" or "no, that's wrong" for each; from the phone, and able to
catch up after missing a day or two.

## Decided

- **One board page**, `GET /board/review[?day=YYYY-MM-DD]`: a strip of the last 14 days with each
  day's done count (the calendar; today and the chosen day marked), then the chosen day (today by
  default): every item that reached done that day, video items first (title, ask, QA summary, an
  inline `<video>`, the verify label), then a "No video (K)" list with why ("no QA run", "test
  output only", "video expired"). Server-rendered, no JavaScript; its CSP allows media and forms
  from itself only. Other days are a 404.
- **The day is New York's**, midnight to midnight like the digest (`store.OrchDayZone`, or
  `BoardConfig.Location`): the days are local midnights built with `time.Date`, so a DST change
  does not shift them, and an item belongs to the day of its last entry into done
  (`store.DoneBetween`, from the transition events).
- **The marks are events**, nothing new is stored: "As expected" is `Store.Reviewed` (event
  `reviewed`; it verifies an item not yet verified, "verified by the user", and leaves a verified
  or failed one as it is); "Not what I expected" is the existing `Store.Reopen`, the item page
  shows "reviewed by you", and `store.ReviewOf` reads video, reason, summary and marks for the
  page, the item page and the standup.
- **Reopen works on done items, at P2**: the user's sentence (required) is the follow-up's ask,
  with the QA video's link appended (`--slack-link` as the base; a relative link without it); the
  done item becomes failed, "reopened by the user (filed #N)". A failed done proof still files P1.
  Both actions take the user's token only (403 else), are cross-origin protected like the builder
  post, and redirect back to the day at the next video (`#item-N`); an item with a mark shows no
  buttons.
- **The 09:00 standup** gets one line, "Yesterday: N done, M with video: <link>", none when
  nothing reached done the day before.

## Out of scope

- Changing how QA records the MP4 (skills/qa, the harness).
- Stitching videos into one reel or editing them.
- Per-day review progress or thumbnails on the calendar (just the count).
- A separate Slack message or channel for the review (the standup line only).
- Days older than 14, and the mobile app (the board page works on the phone's browser).

# Video review of done tickets: today and the last two weeks

Date: 2026-12-23 (item #44, plan P1).

## Context

The user asked: "For all tickets moved to done that day, I'd like to be able to somehow easily
review the mp4 attached to them to verify they are what I expected." The spec is
[let-s-scope-out-a-new-loop-feature-for-all-ticke.md](../specs/let-s-scope-out-a-new-loop-feature-for-all-ticke.md).
No question was deferred to the agent.

## Decision

| # | Question | Decision |
|---|---|---|
| S1 | Where does the review happen? | A board page: "today view and calendar view where I can view up to two weeks? Just in case I miss a day or two" |
| S2 | Which items appear on a day? | Every item done that day, videos first, the rest listed below tagged "no video" with why: "Your recommendation works" |
| S3 | What counts as "that day"? | Midnight to midnight, New York time, like the digest: "Midnight to midnight is fine" |
| M1 | What do the two buttons do? | "As expected" adds a "reviewed by you" mark (and verifies an unverified item); "Not what I expected" takes a sentence, marks the item failed and files the P2 follow-up, extending Reopen to done items: "Recommendation works" |
| M2 | What does the calendar show per day? | The number of items done that day: "Just the number is fine" |
| M3 | Does the loop point the user to the page? | One line in the 09:00 standup, "Yesterday: N done, M with video: <review link>", none when nothing was done: "that's fine" |

## Not done

Nothing is built yet: later pieces of plan P1 build it; the engineering blueprint is written
separately.

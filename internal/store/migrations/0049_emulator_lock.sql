-- An emulator item no longer holds the runner's emulator for its whole run: the runner locks it per
-- harness command (#145, docs/decisions/2026-12-24-emulator-lock-per-command.md). The old default
-- per-runner limit of 1 goes, so emulator items are claimed whenever a slot is free; a limit the
-- user set to something else, and emulator_total, stay.
UPDATE control SET limits = json_remove(limits, '$.emulator')
WHERE json_extract(limits, '$.emulator') = 1;

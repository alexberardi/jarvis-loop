-- Automated QA (docs/decisions/2026-12-23-automated-qa.md): a qa item's QA runs so far, and why
-- automated QA left it to the user (a category, or "attempts"; '' when it did not).
ALTER TABLE items ADD COLUMN qa_attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE items ADD COLUMN qa_user TEXT NOT NULL DEFAULT '';

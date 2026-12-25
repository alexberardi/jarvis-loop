-- The agent whose review set security_review (#181): the independent review that follows must be
-- another agent (docs/decisions/2026-12-25-security-review-approves-content-holds.md).
ALTER TABLE items ADD COLUMN security_agent TEXT NOT NULL DEFAULT '';

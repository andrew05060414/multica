-- Dropping the columns drops their CHECK constraints with them. External AI
-- members stay members; they only lose the label.
ALTER TABLE workspace_invitation DROP COLUMN IF EXISTS member_kind;

ALTER TABLE member DROP COLUMN IF EXISTS kind;

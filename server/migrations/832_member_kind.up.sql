-- Identity type of a workspace member, separate from role. 'external_ai' marks
-- an AI assistant that runs outside Multica (ChatGPT, Grok, Gemini...) and
-- signs in as an ordinary member account; Multica's own agents live in the
-- agent table and are unaffected. role still decides permissions.
--
-- The defaults are constants, which keeps both ADD COLUMNs catalog-only, the
-- same as 699. An invitation records the kind its invitee joins as.
ALTER TABLE member
    ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'human';

ALTER TABLE member
    DROP CONSTRAINT IF EXISTS member_kind_check,
    ADD CONSTRAINT member_kind_check
    CHECK (kind IN ('human', 'external_ai'));

ALTER TABLE workspace_invitation
    ADD COLUMN IF NOT EXISTS member_kind TEXT NOT NULL DEFAULT 'human';

ALTER TABLE workspace_invitation
    DROP CONSTRAINT IF EXISTS workspace_invitation_member_kind_check,
    ADD CONSTRAINT workspace_invitation_member_kind_check
    CHECK (member_kind IN ('human', 'external_ai'));

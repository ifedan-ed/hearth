-- +goose Up
-- Invitations (docs/plans/organisations.md, O1): an admin, or a group's
-- admin for that group, invites a person by address; the person opens a
-- mailed link, chooses their own username and password and arrives
-- signed in.

-- A group's admins (group admins) may invite people into that group and
-- nothing more; Hearth's admins set them in the group's dialog.
ALTER TABLE group_members ADD COLUMN manager boolean NOT NULL DEFAULT false;

CREATE TABLE invites (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- Kept lower-cased, so one open invitation per address holds by the
    -- index below whatever case was typed.
    email         text NOT NULL CHECK (email ~ '^[^@\s]+@[^@\s]+$' AND length(email) <= 254 AND email = lower(email)),
    display_name  text NOT NULL DEFAULT '' CHECK (length(display_name) <= 128),
    -- The groups the new account joins; one that is deleted meanwhile is
    -- skipped at acceptance.
    group_ids     bigint[] NOT NULL DEFAULT '{}',
    invited_by    bigint REFERENCES users (id) ON DELETE SET NULL,
    -- SHA-256 of the link's 256 random bits; the link itself is only in
    -- the mail. A resend replaces it, so the older link stops working.
    token_hash    bytea NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    -- How long each link is valid, chosen at the invitation.
    days          integer NOT NULL CHECK (days BETWEEN 1 AND 30),
    created_at    timestamptz NOT NULL DEFAULT now(),
    sent_at       timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL,
    accepted_at   timestamptz,
    accepted_user bigint REFERENCES users (id) ON DELETE SET NULL,
    revoked_at    timestamptz
);
-- One open invitation per address: inviting again replaces it.
CREATE UNIQUE INDEX invites_open_email ON invites (email) WHERE accepted_at IS NULL AND revoked_at IS NULL;
CREATE INDEX invites_open_created ON invites (created_at) WHERE accepted_at IS NULL AND revoked_at IS NULL;
CREATE INDEX invites_invited_by ON invites (invited_by);
CREATE INDEX invites_accepted_user ON invites (accepted_user);

-- +goose Down
DROP TABLE invites;
ALTER TABLE group_members DROP COLUMN manager;

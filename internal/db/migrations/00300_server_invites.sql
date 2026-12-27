-- +goose Up
-- Invitations between servers (internal/talk invites.go; docs/decisions.md,
-- "Invitations between servers"): Open Cloud Mesh's invite flow. Somebody
-- here gives an invitation's link to a person of another server; when that
-- person accepts it there, the two are in each other's contacts.
--
-- Expand only: a new table, and one more state of a contact.
CREATE TABLE server_invites (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    token       text NOT NULL UNIQUE,
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- accepted_by is who accepted it: an invitation is for one person.
    accepted_by bigint REFERENCES users (id) ON DELETE CASCADE,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL
);
CREATE INDEX server_invites_user ON server_invites (user_id);
CREATE INDEX server_invites_accepted ON server_invites (accepted_by);
CREATE INDEX server_invites_expires ON server_invites (expires_at);

-- known: one invited the other, and they have no chat yet. A chat either
-- starts is accepted without asking.
ALTER TABLE talk_contacts DROP CONSTRAINT talk_contacts_state_check;
-- previous-release-safe: a widened CHECK (one more state); every existing row still passes
ALTER TABLE talk_contacts ADD CONSTRAINT talk_contacts_state_check
    CHECK (state IN ('asked', 'refused', 'waiting', 'declined', 'accepted', 'known'));

-- +goose Down
DELETE FROM talk_contacts WHERE state = 'known';
ALTER TABLE talk_contacts DROP CONSTRAINT talk_contacts_state_check;
ALTER TABLE talk_contacts ADD CONSTRAINT talk_contacts_state_check
    CHECK (state IN ('asked', 'refused', 'waiting', 'declined', 'accepted'));
DROP TABLE server_invites;

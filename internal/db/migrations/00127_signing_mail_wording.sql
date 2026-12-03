-- +goose Up
-- The admins' wording of the signing mails (internal/signing mailtpl.go):
-- for each mail ("invite", "reminder", ...), its subject and opening
-- sentence with placeholders from a fixed list. A mail missing here, or
-- an empty value, takes Hearth's own wording.
ALTER TABLE signing_settings ADD COLUMN mail_wording jsonb NOT NULL DEFAULT '{}'
    CHECK (jsonb_typeof(mail_wording) = 'object');

-- +goose Down
ALTER TABLE signing_settings DROP COLUMN mail_wording;

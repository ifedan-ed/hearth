-- +goose Up
-- Blobs uploaded to IMAP accounts (attachments being written, a message
-- to import): IMAP has no place for them until the message is made, so
-- Hearth keeps them here for a day, where every instance sees them.
CREATE TABLE mail_blobs (
    key        text PRIMARY KEY,
    data       bytea NOT NULL,
    expires_at timestamptz NOT NULL
);
CREATE INDEX mail_blobs_expiry ON mail_blobs (expires_at);

-- +goose Down
DROP TABLE mail_blobs;

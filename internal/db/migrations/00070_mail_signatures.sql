-- +goose Up
-- Signatures and the composer's default font (docs/design.md, "Mail:
-- signatures and the composer"; decisions.md, 2026-11-27).
--
-- mail_signatures: one signature per sending address of a mailbox, kept
-- by Hearth rather than on the mail server, so it works the same on
-- every kind of mailbox (JMAP, IMAP, Gmail, Microsoft) and carries the
-- choices a server's identity has no place for. A row with empty html is
-- a signature the person removed: kept, so a server's own signature is
-- not copied in again (Hearth copies one once, the first time it sees an
-- address with no row). email is the identity's address, lower case.
-- position: where the signature goes in a reply or forward, above or
-- below the quoted message.
CREATE TABLE mail_signatures (
    account_id bigint NOT NULL REFERENCES mail_accounts (id) ON DELETE CASCADE,
    email      text NOT NULL CHECK (email = lower(email) AND email <> ''),
    html       text NOT NULL,
    on_new     boolean NOT NULL DEFAULT true,
    on_reply   boolean NOT NULL DEFAULT true,
    position   text NOT NULL DEFAULT 'above' CHECK (position IN ('above', 'below')),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, email)
);

-- Pictures in signatures (a logo, a photo), served to the person's own
-- pages by id and sent inside each message as an inline part (cid:), so
-- they show in Gmail, Outlook and Apple Mail without remote loading.
CREATE TABLE mail_signature_pictures (
    id         uuid PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    mime       text NOT NULL CHECK (mime IN ('image/png', 'image/jpeg', 'image/gif', 'image/webp')),
    data       bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX mail_signature_pictures_user ON mail_signature_pictures (user_id);

-- The composer's default font and size, per person: what new text is
-- written in and what each message's body is wrapped in when sent.
ALTER TABLE mail_prefs
    ADD COLUMN compose_font text NOT NULL DEFAULT 'sans',
    ADD COLUMN compose_size smallint NOT NULL DEFAULT 11;

-- +goose Down
ALTER TABLE mail_prefs DROP COLUMN compose_size, DROP COLUMN compose_font;
DROP TABLE mail_signature_pictures;
DROP TABLE mail_signatures;

-- +goose Up
-- Keeping people's mail passwords across the move to Hearth checking
-- (internal/mailprov passwordimport.go; docs/mail-integration.md, "Mail
-- passwords from before"). A mailbox the reconcile links (one that was on
-- the mail server before Hearth) has a password its person already uses in
-- their mail programs. Hearth Mail hands Hearth that password's hash once,
-- and Hearth keeps it as one ordinary Mail app password named "Mail", so
-- the programs go on signing in when the domain is switched to Hearth
-- checking.
--
-- An app password Hearth makes is random and kept as its SHA-256
-- (token_hash), found by that hash. An imported one was chosen by a
-- person, so it is kept as the slow Argon2id hash the mail server made
-- (password_hash, a PHC string) and checked only for the mailbox's owner
-- (internal/auth signin.go, keptMailPassword). A row has exactly one of
-- the two. Only Argon2id is taken: anything else is not imported and is
-- listed for the admin instead. An imported password is a Mail one only:
-- it never opens files.
--
-- Releases from before this one never read password_hash, find app
-- passwords only by token_hash (which is NULL here, so matches nothing)
-- and read a NULL token_hash as an empty one: an imported password is
-- refused there and nothing else changes. The table is small (a few rows
-- per person); the checks read it once under the lock, bounded as 00171's.
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_passwords
    ALTER COLUMN token_hash DROP NOT NULL,
    ADD COLUMN password_hash text CHECK (password_hash LIKE '$argon2id$%' AND length(password_hash) <= 256),
    ADD CONSTRAINT app_passwords_one_secret CHECK ((token_hash IS NULL) <> (password_hash IS NULL)),
    ADD CONSTRAINT app_passwords_imported_mail CHECK (password_hash IS NULL OR scope = 'mail');
-- The owner's imported passwords are read at each mail sign-in that is not
-- one of Hearth's own app passwords.
CREATE INDEX app_passwords_imported ON app_passwords (user_id) WHERE password_hash IS NOT NULL;

-- One row per person whose linked mailbox's password is to be, or was,
-- imported. 'waiting': to ask Hearth Mail (written with the link);
-- 'imported': done, never asked again (revoking the app password does not
-- bring it back); 'unsupported': the mail server's hash is not Argon2id
-- (format names which: bcrypt, plain, none, ...; or refused when Hearth
-- Mail would not answer for this account), listed on Administration,
-- Mailboxes, and asked again at the next run. The hash itself is never
-- written here. Gone with the person.
CREATE TABLE mail_password_imports (
    user_id    bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    address    text NOT NULL CHECK (length(address) <= 254),
    outcome    text NOT NULL DEFAULT 'waiting' CHECK (outcome IN ('waiting', 'imported', 'unsupported')),
    format     text NOT NULL DEFAULT '' CHECK (length(format) <= 32),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- People linked before this release (the reconcile's audit rows say which
-- mailboxes were linked rather than made by Hearth, whose passwords are
-- Hearth's own random ones): waiting, for the admin's Import now.
INSERT INTO mail_password_imports (user_id, address)
SELECT DISTINCT p.user_id, p.address
FROM mail_provisioned p
JOIN audit_log a ON a.action = 'admin.mail_linked' AND a.target_type = 'user' AND a.target_id = p.user_id::text
    AND a.details->>'how' = 'linked' AND lower(a.details->>'address') = p.address
WHERE p.user_id IS NOT NULL AND p.delete_at IS NULL
ON CONFLICT (user_id) DO NOTHING;

-- +goose Down
-- Code from before this migration cannot check an imported password, and
-- its token_hash must be set: the imported ones go.
SET LOCAL lock_timeout = '5s';
DROP TABLE mail_password_imports;
DELETE FROM app_passwords WHERE password_hash IS NOT NULL;
DROP INDEX app_passwords_imported;
ALTER TABLE app_passwords
    DROP CONSTRAINT app_passwords_imported_mail,
    DROP CONSTRAINT app_passwords_one_secret,
    DROP COLUMN password_hash,
    ALTER COLUMN token_hash SET NOT NULL;

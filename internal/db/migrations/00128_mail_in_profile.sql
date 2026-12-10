-- +goose Up
-- The person's Hearth Mail mailboxes in the phone's configuration
-- profile, as Exchange ActiveSync accounts (internal/mailprov
-- profilemail.go): an admin switch, and each mailbox password made for a
-- profile, tied to the profile's Hearth app password.

-- Off until an admin turns it on (Administration, Mailboxes).
ALTER TABLE mail_provisioning ADD COLUMN mail_in_profile boolean NOT NULL DEFAULT false;

-- One mailbox app password a profile carries. When the profile's Hearth
-- app password goes (revoked in the app or on the web, the account
-- deleted), app_password_id turns NULL and the sweep revokes the mailbox
-- password on the mail server, then removes the row: removing the profile's
-- access removes its mail access too.
CREATE TABLE mail_device_passwords (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    app_password_id bigint REFERENCES app_passwords (id) ON DELETE SET NULL,
    address         text NOT NULL CHECK (length(address) <= 254),
    remote_account  text NOT NULL CHECK (length(remote_account) <= 64),
    credential_id   text NOT NULL CHECK (length(credential_id) <= 64),
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX mail_device_passwords_app ON mail_device_passwords (app_password_id);
CREATE INDEX mail_device_passwords_gone ON mail_device_passwords (id) WHERE app_password_id IS NULL;

-- +goose Down
DROP TABLE mail_device_passwords;
ALTER TABLE mail_provisioning DROP COLUMN mail_in_profile;

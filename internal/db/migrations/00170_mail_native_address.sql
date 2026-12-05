-- +goose Up
-- The channel to Hearth Mail (internal/mailchannel) names a person by
-- their mailbox address on every request (the spam filter's contacts
-- lookup, recipient search, sign-in checks): the native mailbox of an
-- address is found by this index, not by reading every native row.
CREATE INDEX mail_accounts_native_address ON mail_accounts (lower(username)) WHERE native;

-- +goose Down
DROP INDEX mail_accounts_native_address;

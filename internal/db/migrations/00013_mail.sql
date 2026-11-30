-- +goose Up
-- Mail (phase 3). A person's mailboxes, each signed in on its own: JMAP
-- servers directly, IMAP and SMTP servers through Hearth's connector
-- (internal/imapjmap). The mail itself stays on the mail servers; Hearth
-- keeps only how to reach each mailbox.
CREATE TABLE mail_accounts (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id      bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- jmap: a JMAP server; imap: IMAP and SMTP through the connector.
    kind         text NOT NULL CHECK (kind IN ('jmap', 'imap')),
    -- oauth: the server's own sign-in page; password: a password or app
    -- password; token: an API token (JMAP Bearer).
    auth         text NOT NULL CHECK (auth IN ('oauth', 'password', 'token')),
    -- The JMAP base URL, or the IMAP server's host, for the account list.
    server       text NOT NULL,
    -- The address or login shown for the account.
    username     text NOT NULL,
    -- Everything needed to reach the account that is not secret: the
    -- session URL, IMAP and SMTP hosts and ports, the OAuth client and
    -- endpoints, identities (internal/mailapp.Settings).
    settings     jsonb NOT NULL DEFAULT '{}',
    -- The secret (password, token, or OAuth refresh and access tokens),
    -- sealed with the master key and bound to this row (secretbox).
    secret       bytea NOT NULL,
    -- Why the account does not work now, for the account list; empty when
    -- it does. needs_signin: only signing in again will fix it.
    error        text NOT NULL DEFAULT '',
    needs_signin boolean NOT NULL DEFAULT false,
    position     int NOT NULL DEFAULT 0,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX mail_accounts_user ON mail_accounts (user_id, position, id);
-- One account per login per server per person: signing in again renews it.
CREATE UNIQUE INDEX mail_accounts_login ON mail_accounts (user_id, kind, lower(server), lower(username));

-- Per person: the view to open first (the page carries its inbox), and
-- whether search by meaning reads their mail (off until they switch it on).
CREATE TABLE mail_prefs (
    user_id     bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    view        text NOT NULL DEFAULT '',
    semantic    boolean NOT NULL DEFAULT false,
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- OAuth clients Hearth registered with mail servers by dynamic client
-- registration (RFC 7591), once per authorisation server (its issuer).
CREATE TABLE mail_oauth_clients (
    issuer     text PRIMARY KEY,
    client_id  text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE mail_oauth_clients;
DROP TABLE mail_prefs;
DROP TABLE mail_accounts;

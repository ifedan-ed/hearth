-- +goose Up
-- Passwords (internal/passwords, docs/decisions.md "Passwords"): each
-- member's account on Hearth's Vaultwarden and their Passwords settings.
-- The vaults themselves live in Vaultwarden, encrypted in the browser;
-- nothing here opens them without Hearth's master key.
CREATE TABLE password_accounts (
    user_id     bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    -- The account's sign-in name on Vaultwarden (and in Bitwarden's apps):
    -- <username>@<VAULTWARDEN_EMAIL_DOMAIN> when it was made, kept as made.
    email       text NOT NULL UNIQUE CHECK (length(email) BETWEEN 3 AND 320),
    -- Vaultwarden's id for the account (a UUID).
    vw_id       text NOT NULL UNIQUE CHECK (length(vw_id) BETWEEN 1 AND 64),
    -- The account's API key, sealed with the master key
    -- ("passwords:api-key:<user_id>"): how Hearth gets the person's
    -- Vaultwarden token.
    api_key_sealed bytea NOT NULL,
    -- Hearth's device id on Vaultwarden for this account, so its sign-ins
    -- reuse one device row.
    device_id   uuid NOT NULL,
    -- "Unlock with Hearth's sign-in": the user key sealed with the master
    -- key ("passwords:user-key:<user_id>") while it is on, NULL when off.
    unlock_with_signin boolean NOT NULL DEFAULT true,
    user_key_sealed bytea,
    -- Minutes without use before the vault locks itself, and seconds before
    -- a copied value is cleared from the clipboard (0: never).
    auto_lock_minutes int NOT NULL DEFAULT 15 CHECK (auto_lock_minutes IN (1, 5, 15, 30, 60, 240)),
    clipboard_seconds int NOT NULL DEFAULT 30 CHECK (clipboard_seconds IN (0, 10, 20, 30, 60, 120)),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (unlock_with_signin OR user_key_sealed IS NULL)
);

-- +goose Down
DROP TABLE password_accounts;

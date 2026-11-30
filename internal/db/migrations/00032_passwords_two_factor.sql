-- +goose Up
-- Passwords: "Require two-factor for unlock with Hearth's sign-in"
-- (internal/passwords; docs/decisions.md, "Passwords: two-factor is the
-- owner's choice"). On: the sealed vault key is released only to a
-- session that passed a second factor. Off by default: Maintainer chose not
-- to force it.
ALTER TABLE password_accounts ADD COLUMN unlock_needs_two_factor boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE password_accounts DROP COLUMN unlock_needs_two_factor;

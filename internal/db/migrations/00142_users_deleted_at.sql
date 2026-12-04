-- +goose Up
-- An account deleted while a retention policy keeps its owner's deleted
-- files (security_policies.keep_days, O7) is not removed at once: that
-- would delete its trash and versions within the kept days. It is
-- disabled and marked here instead, and the daily users.finish_deletions
-- removes it once the longest keep_days covering it have passed since
-- deleted_at (internal/users, Delete). Enabling the account again clears
-- the mark: the deletion is undone.
ALTER TABLE users ADD COLUMN deleted_at timestamptz;
ALTER TABLE users ADD CONSTRAINT users_deleted_is_disabled CHECK (deleted_at IS NULL OR disabled_at IS NOT NULL);

-- +goose Down
ALTER TABLE users DROP CONSTRAINT users_deleted_is_disabled;
ALTER TABLE users DROP COLUMN deleted_at;

-- +goose Up
-- Storage quotas beyond one person at a time (roadmap, Phase 12;
-- internal/quota). A person's effective quota is, in order: their own,
-- the largest of their groups' quotas, the default, else no limit.
-- internal/quota.Resolve is the one place that rule is written.
--
-- users.quota_bytes, the person's own quota: NULL now means "none of
-- their own" (a group's or the default applies; with neither, no limit,
-- as before), and -1 is an own "No limit" that a group or the default
-- cannot narrow. The previous release reads -1 as no limit too (its
-- checks treat any limit under 0 as none) and never writes it, so the
-- wider check below changes nothing for it. users is small (one row a
-- person); the constraint is added NOT VALID and validated after, so the
-- table is never held for a scan under the strong lock.
SET LOCAL lock_timeout = '5s';
ALTER TABLE users DROP CONSTRAINT users_quota_bytes_check;
-- previous-release-safe: widened CHECK (allows -1, which the previous release reads as no limit and never writes)
ALTER TABLE users ADD CONSTRAINT users_quota_bytes_check CHECK (quota_bytes IS NULL OR quota_bytes >= -1) NOT VALID;
ALTER TABLE users VALIDATE CONSTRAINT users_quota_bytes_check;

-- A group's quota (Administration, Groups): NULL for none.
ALTER TABLE groups ADD COLUMN quota_bytes bigint CHECK (quota_bytes IS NULL OR quota_bytes >= 0);

-- The default quota (Administration, Users): one row; NULL for none.
CREATE TABLE storage_settings (
    id                  boolean PRIMARY KEY DEFAULT true CHECK (id),
    default_quota_bytes bigint CHECK (default_quota_bytes IS NULL OR default_quota_bytes >= 0),
    updated_at          timestamptz NOT NULL DEFAULT now()
);
INSERT INTO storage_settings DEFAULT VALUES;

-- +goose Down
DROP TABLE storage_settings;
ALTER TABLE groups DROP COLUMN quota_bytes;
UPDATE users SET quota_bytes = NULL WHERE quota_bytes = -1;
ALTER TABLE users DROP CONSTRAINT users_quota_bytes_check;
ALTER TABLE users ADD CONSTRAINT users_quota_bytes_check CHECK (quota_bytes IS NULL OR quota_bytes >= 0);

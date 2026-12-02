-- +goose Up
-- Problem reports sent from the native apps (internal/appreports): what
-- the person wrote and the app added (error kinds and codes, never file
-- names), with the app's platform, version, build and device kind.
-- Admins read them under Administration, Problem reports; they are kept
-- 30 days. An account's reports go with the account.
CREATE TABLE app_reports (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    platform   text NOT NULL CHECK (platform IN ('ios', 'android', 'macos')),
    version    text NOT NULL CHECK (length(version) <= 64),
    build      integer NOT NULL CHECK (build >= 0),
    device     text NOT NULL CHECK (length(device) <= 64),
    text       text NOT NULL CHECK (length(text) <= 65536),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX app_reports_user_id ON app_reports (user_id);
-- The list (newest first) and the purge (older than 30 days) both read
-- this index.
CREATE INDEX app_reports_created_at ON app_reports (created_at);

-- +goose Down
DROP TABLE app_reports;

-- +goose Up
-- How a backup code's hash was made (internal/auth security.go). Codes
-- from before 2026-12-04 are 50 random bits kept as a bare SHA-256
-- (version 1): someone holding a copy of the database could try all of
-- them offline in hours. New codes are 80 bits, kept as an HMAC-SHA-256
-- under a key derived from the master key, with the account's id in the
-- message (version 2): a copy of the database alone tells nothing.
-- The old codes keep working until they are used or the person makes new
-- ones, and a typed code is checked against a row only by that row's own
-- version, so no code ever matches by the other's rule.
ALTER TABLE backup_codes ADD COLUMN version smallint NOT NULL DEFAULT 1 CHECK (version IN (1, 2));

-- +goose Down
ALTER TABLE backup_codes DROP COLUMN version;

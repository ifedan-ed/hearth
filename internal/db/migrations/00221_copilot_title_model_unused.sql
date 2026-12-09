-- +goose Up
-- Chat titles are made by the model the chat answers with (Maintainer,
-- 2026-12-09: docs/decisions.md, "Chat titles use the chat's own
-- model"); the admins' separate title model is gone. Its stored value is
-- cleared, and this release no longer reads or writes the column; the
-- column itself is dropped in a later release (expand and contract: the
-- previous release still selects it, and reads '' as "no title model").
UPDATE ai_settings SET title_model = '';

-- +goose Down
-- The value chosen before cannot be known again; the column stays.
SELECT 1;

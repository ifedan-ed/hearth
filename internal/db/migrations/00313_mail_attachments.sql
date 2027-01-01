-- +goose Up
-- Mail's attachments join the index (internal/index/mailsrc). Reading the
-- scans and pictures among them is a switch of its own, off until an
-- admin turns it on: with a paid provider (OCR_PROVIDER) it costs by the
-- page, and mail alone can be read without the backlog of Files.
SET LOCAL lock_timeout = '5s';
ALTER TABLE index_settings ADD COLUMN ocr_mail boolean NOT NULL DEFAULT false;

-- Every mailbox is listed again from the top, once: a message with files
-- is read again for their names and has them queued, one without is found
-- unchanged. The place its changes are read from stays.
UPDATE mail_index_accounts SET backfill_done = false, anchor = '';

-- +goose Down
DELETE FROM index_docs WHERE kind = 'mail' AND ref LIKE '%:%:%';
ALTER TABLE index_settings DROP COLUMN ocr_mail;

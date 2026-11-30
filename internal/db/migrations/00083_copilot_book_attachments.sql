-- +goose Up
-- A book attached to a question (internal/copilot books.go): a PDF of
-- more than 200 pages, an EPUB, or a document too long to read whole is
-- attached as a book. Its body is a short description (its pages and
-- table of contents), not its text: the book tools read it a part at a
-- time, so a 2,000-page book never goes to the model whole.
ALTER TABLE copilot_attachments DROP CONSTRAINT copilot_attachments_kind_check;
ALTER TABLE copilot_attachments ADD CONSTRAINT copilot_attachments_kind_check CHECK (kind IN ('picture', 'document', 'book'));

-- +goose Down
DELETE FROM copilot_attachments WHERE kind = 'book';
ALTER TABLE copilot_attachments DROP CONSTRAINT copilot_attachments_kind_check;
ALTER TABLE copilot_attachments ADD CONSTRAINT copilot_attachments_kind_check CHECK (kind IN ('picture', 'document'));

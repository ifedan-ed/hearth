-- +goose Up
-- The pictures on a PDF's pages a tool result showed the model beside the
-- pages' text (read_pages, read_file on a PDF; internal/pagefigures), as
-- references "file:page:n", read again as the person each time the
-- branch is sent, as pictures (view_picture's files) are: no picture data
-- is kept with the chat. Expand only: a new column the previous release
-- neither reads nor writes.
ALTER TABLE copilot_messages ADD COLUMN page_pictures text[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE copilot_messages DROP COLUMN page_pictures;

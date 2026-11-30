-- +goose Up
-- Talk: a file's own chat (decisions.md, "A file's chat"). A room of kind
-- 'file' per file, named after it; whoever can read the file joins it by
-- opening it. file_id has no foreign key on purpose: inserting a room
-- would then lock the file's fs_entries row, outside the files code's one
-- lock order (internal/files feed.go); a chat outlives its file.
ALTER TABLE talk_rooms DROP CONSTRAINT talk_rooms_kind_check;
ALTER TABLE talk_rooms ADD CONSTRAINT talk_rooms_kind_check CHECK (kind IN ('direct', 'group', 'file'));
ALTER TABLE talk_rooms ADD COLUMN file_id bigint UNIQUE;
ALTER TABLE talk_rooms ADD CONSTRAINT talk_rooms_file_check CHECK ((kind = 'file') = (file_id IS NOT NULL));

-- +goose Down
DELETE FROM talk_rooms WHERE kind = 'file';
ALTER TABLE talk_rooms DROP CONSTRAINT talk_rooms_file_check;
ALTER TABLE talk_rooms DROP COLUMN file_id;
ALTER TABLE talk_rooms DROP CONSTRAINT talk_rooms_kind_check;
ALTER TABLE talk_rooms ADD CONSTRAINT talk_rooms_kind_check CHECK (kind IN ('direct', 'group'));

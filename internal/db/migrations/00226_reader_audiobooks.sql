-- +goose Up
-- Audiobooks in the reader's Library (internal/reader audiobook.go;
-- docs/decisions.md, "Audiobooks in the Library"). An audiobook is an
-- .m4b file, or a folder of audio files a person added as one book; its
-- row in reader_progress is keyed by that file's or folder's entry, as a
-- book's is, so where one is in it, its bookmarks and its shelves are
-- kept in the tables that keep them for books.
--
-- Expand only: the kind's CHECK is widened and a table is new.

-- The kind's CHECK, widened by one kind (dropped and added again).
ALTER TABLE reader_progress DROP CONSTRAINT reader_progress_kind_check;
-- previous-release-safe: a widened CHECK (one more kind); the previous release never writes it, lists such a row in the Library and answers not_readable or not_found when it is opened
ALTER TABLE reader_progress ADD CONSTRAINT reader_progress_kind_check CHECK (kind IN ('epub', 'pdf', 'audiobook'));

-- What was read from an audiobook's files: its tracks, chapters, length
-- and where its cover lies (meta, as internal/reader's audioMeta), read
-- once and kept until the files change. etag is the files' state it was
-- read at: an .m4b's own etag, or for a folder a hash of its audio
-- files' ids and etags. The length, narrator and whether there is a cover
-- are columns of their own, so the Library lists audiobooks without
-- reading every book's chapters. Nothing here is a person's: it says
-- only what the files say, and is handed out only to who can read them.
CREATE TABLE reader_audiobooks (
    file_id   bigint PRIMARY KEY REFERENCES fs_entries (id) ON DELETE CASCADE,
    etag      text NOT NULL,
    duration  double precision NOT NULL DEFAULT 0,
    narrator  text NOT NULL DEFAULT '',
    has_cover boolean NOT NULL DEFAULT false,
    meta      jsonb NOT NULL,
    read_at   timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE reader_audiobooks;
DELETE FROM reader_bookmarks b USING reader_progress p WHERE p.user_id = b.user_id AND p.file_id = b.file_id AND p.kind = 'audiobook';
DELETE FROM reader_progress WHERE kind = 'audiobook';
ALTER TABLE reader_progress DROP CONSTRAINT reader_progress_kind_check;
ALTER TABLE reader_progress ADD CONSTRAINT reader_progress_kind_check CHECK (kind IN ('epub', 'pdf'));

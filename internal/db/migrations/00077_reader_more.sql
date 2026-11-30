-- +goose Up
-- The reader made complete (docs/decisions.md, "The reader made
-- complete", 2026-11-27): highlight styles, bookmarks, a person's reading
-- comfort for books, the Library's authors and shelves.

-- A highlight is drawn as a highlight (a colour behind the words), an
-- underline or a strike-through, in its colour.
ALTER TABLE reader_marks ADD COLUMN style text NOT NULL DEFAULT 'highlight'
    CHECK (style IN ('highlight', 'underline', 'strike'));
-- The highlights hub lists a person's highlights across every file, the
-- newest first.
CREATE INDEX reader_marks_recent ON reader_marks (user_id, created_at DESC, id DESC);

-- Bookmarks: places in a file one wants to come back to, with a label
-- (the page or chapter, or one's own words), one's own as marks are.
CREATE TABLE reader_bookmarks (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    file_id    bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    -- The reader's own place, as reader_progress.position.
    position   jsonb NOT NULL,
    percent    real NOT NULL DEFAULT 0 CHECK (percent BETWEEN 0 AND 100),
    label      text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX reader_bookmarks_file ON reader_bookmarks (user_id, file_id);
CREATE INDEX reader_bookmarks_by_file ON reader_bookmarks (file_id);

-- A book's look: the typeface, the space between lines, the margins, and
-- whether it scrolls or turns pages.
ALTER TABLE user_reader
    ADD COLUMN font text NOT NULL DEFAULT 'original' CHECK (font IN ('original', 'sans', 'literata', 'atkinson')),
    ADD COLUMN line_height real NOT NULL DEFAULT 1.65 CHECK (line_height BETWEEN 1.2 AND 2.2),
    ADD COLUMN margins text NOT NULL DEFAULT 'normal' CHECK (margins IN ('small', 'normal', 'large')),
    ADD COLUMN flow text NOT NULL DEFAULT 'scroll' CHECK (flow IN ('scroll', 'pages'));

-- The Library: a book's author as the book says (kept when it is opened,
-- like its title), and one's own shelves.
ALTER TABLE reader_progress ADD COLUMN author text NOT NULL DEFAULT '';
CREATE TABLE reader_shelves (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, name)
);
CREATE TABLE reader_shelf_files (
    shelf_id bigint NOT NULL REFERENCES reader_shelves (id) ON DELETE CASCADE,
    file_id  bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    added_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (shelf_id, file_id)
);
CREATE INDEX reader_shelf_files_by_file ON reader_shelf_files (file_id);

-- +goose Down
DROP TABLE reader_shelf_files;
DROP TABLE reader_shelves;
ALTER TABLE reader_progress DROP COLUMN author;
ALTER TABLE user_reader DROP COLUMN flow, DROP COLUMN margins, DROP COLUMN line_height, DROP COLUMN font;
DROP TABLE reader_bookmarks;
DROP INDEX reader_marks_recent;
ALTER TABLE reader_marks DROP COLUMN style;

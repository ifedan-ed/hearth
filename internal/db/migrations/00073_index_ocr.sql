-- +goose Up
-- Text recognition for the content index (docs/copilot-v2.md, step S2b):
-- scans and pictures with no text layer (index_texts.ocr_wanted) are read
-- in the background, a page a job, in the "ocr" job lane; the words feed
-- search and the Copilot and are never written into the person's file.

-- The admin's switch and the lane's rates, in pages a minute, by day and
-- in the night window (JOBS_NIGHT_HOURS). The lane pauses under load
-- whatever the rate.
ALTER TABLE index_settings
    ADD COLUMN ocr            boolean NOT NULL DEFAULT true,
    ADD COLUMN ocr_rate_day   integer NOT NULL DEFAULT 4 CHECK (ocr_rate_day BETWEEN 1 AND 10000),
    ADD COLUMN ocr_rate_night integer NOT NULL DEFAULT 60 CHECK (ocr_rate_night BETWEEN 1 AND 10000);

-- How far recognition has come: the page count (0 until the first page
-- is read) and the pages read so far, in order.
ALTER TABLE index_texts
    ADD COLUMN ocr_pages integer NOT NULL DEFAULT 0,
    ADD COLUMN ocr_done  integer NOT NULL DEFAULT 0;

-- What is left to recognise, for the sweep and the admin's count.
CREATE INDEX index_texts_ocr_wanted ON index_texts (read_at) WHERE ocr_wanted;

-- The words of each page read so far, until the last page is read and
-- the whole text goes into index_parts like any other (then these rows
-- go). A page a row, so a deploy or a pause loses at most the page being
-- read.
CREATE TABLE index_ocr_pages (
    hash bytea   NOT NULL REFERENCES index_texts (hash) ON DELETE CASCADE,
    page integer NOT NULL,
    text text    NOT NULL,
    PRIMARY KEY (hash, page)
);

-- +goose Down
DROP TABLE index_ocr_pages;
DROP INDEX index_texts_ocr_wanted;
ALTER TABLE index_texts DROP COLUMN ocr_pages, DROP COLUMN ocr_done;
ALTER TABLE index_settings DROP COLUMN ocr, DROP COLUMN ocr_rate_day, DROP COLUMN ocr_rate_night;

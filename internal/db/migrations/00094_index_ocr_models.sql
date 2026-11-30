-- +goose Up
-- Text recognition on PP-OCR (decisions.md, "Text recognition on PP-OCR";
-- Maintainer, 2026-11-28): pages are read by hearth-ocr's small model, or
-- its tiny one while the server is busy. Which model read each page is
-- kept, so pages read by an older or lesser reader (ocrs before today,
-- tiny under load) are read again by small, after everything else.

-- The model that read a page still being worked through. The rows here
-- now were read by ocrs.
ALTER TABLE index_ocr_pages ADD COLUMN model text NOT NULL DEFAULT 'ocrs';
ALTER TABLE index_ocr_pages ALTER COLUMN model DROP DEFAULT;

-- A finished text's readers, a page each in page order (the pages' rows
-- go when it is finished); ocr_again: it is being read again, its old
-- text still found until the new one replaces it; ocr_reread_at: when a
-- reading again was last given up (the server busy, or a page failed),
-- so it waits a day before the next try.
ALTER TABLE index_texts
    ADD COLUMN ocr_models    text[] NOT NULL DEFAULT '{}',
    ADD COLUMN ocr_again     boolean NOT NULL DEFAULT false,
    ADD COLUMN ocr_reread_at timestamptz;

-- Every text recognised so far was read by ocrs: a page each, up to the
-- 500 pages a text is read to.
UPDATE index_texts SET ocr_models = array_fill('ocrs'::text, ARRAY[least(greatest(ocr_pages, 1), 500)])
WHERE ocr AND NOT ocr_wanted AND state <> 'failed';

-- What is to be read again, newest first.
CREATE INDEX index_texts_ocr_reread ON index_texts (read_at DESC)
    WHERE ocr AND NOT ocr_wanted AND NOT (ocr_models <@ '{small}'::text[]);

-- +goose Down
DROP INDEX index_texts_ocr_reread;
ALTER TABLE index_texts DROP COLUMN ocr_models, DROP COLUMN ocr_again, DROP COLUMN ocr_reread_at;
ALTER TABLE index_ocr_pages DROP COLUMN model;

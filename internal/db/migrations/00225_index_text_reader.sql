-- +goose Up
-- Which reader read a PDF's text: the version of the one reader of a
-- page's text (internal/pdfpage.Version) when the text was stored. 1 is
-- every text from before the column, and every text that is not a PDF's:
-- PDFium's text of all a page draws, seen or not, which gave pages that
-- show a slice of a shared form the text of the whole form (two
-- textbooks held their text ten times over). The index's backfill reads
-- again, once, the PDFs of an older reader whose stored parts repeat,
-- and raises the others' number without reading them (index/jobs.go,
-- queueOldReads). Expand only: a new column with a default, which the
-- previous release neither reads nor writes.
ALTER TABLE index_texts ADD COLUMN reader integer NOT NULL DEFAULT 1;

-- +goose Down
ALTER TABLE index_texts DROP COLUMN reader;

-- +goose Up
-- What a PDF asks of its reader (internal/pdfdetect, internal/pdfneeds):
-- its form fields, signature fields and the likely places to sign or
-- fill, found once per content and kept by the content's SHA-256
-- (fs_entries.content_hash). A copy, or a file that has not changed, is
-- never analysed twice; a change gives the file a new hash and so a new
-- analysis. Rows hold no field values, only where things are and
-- whether they are filled, and are reached only through a file the
-- person may open.
CREATE TABLE pdf_detections (
    content_hash bytea PRIMARY KEY CHECK (length(content_hash) = 32),
    -- version: pdfdetect.Version at the time; an older row is analysed
    -- again when next asked for.
    version int NOT NULL,
    result jsonb NOT NULL,
    -- The counts the bar and the Files badge show, kept as columns so
    -- the listing's lookup and "Needs my signature" read no JSON.
    fill_count int NOT NULL,
    sign_count int NOT NULL,
    pages int NOT NULL,
    took_ms int NOT NULL,
    analysed_at timestamptz NOT NULL DEFAULT now()
);

-- "Needs my signature": the documents with a place to sign.
CREATE INDEX pdf_detections_to_sign ON pdf_detections (content_hash) WHERE sign_count > 0;

-- +goose Down
DROP TABLE pdf_detections;

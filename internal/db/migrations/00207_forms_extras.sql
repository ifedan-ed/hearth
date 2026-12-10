-- +goose Up
-- Forms' extras (internal/forms; docs/decisions.md, "Forms: quizzes,
-- Other, ranking, pictures, QR codes, imports and space pages"). Only new columns and an index on
-- a new column: the previous release reads and writes forms and
-- form_answers as before (expand only).
ALTER TABLE forms
    -- A quiz: each answer is scored by the questions' answer keys (the
    -- body), and the person sees their score now, after the owner
    -- releases the scores (review), or never.
    ADD COLUMN quiz boolean NOT NULL DEFAULT false,
    ADD COLUMN show_score text NOT NULL DEFAULT 'now' CHECK (show_score IN ('now', 'review', 'never')),
    ADD COLUMN scores_released boolean NOT NULL DEFAULT false,
    -- The header picture: a file in the owner's Files (an fs_entries id;
    -- no foreign key, as folder_id: Files' lock order), in the form's
    -- folder. NULL: none.
    ADD COLUMN header_file_id bigint;

-- What lets the person who sent an answer see its score later without
-- naming them: a random receipt carried in the thank-you page's address.
-- Only quizzes' answers have one.
ALTER TABLE form_answers ADD COLUMN receipt text CHECK (receipt IS NULL OR length(receipt) BETWEEN 16 AND 64);
-- previous-release-safe: its rows all have a receipt, a new column the previous release never writes (NULL is outside the index)
CREATE UNIQUE INDEX form_answers_receipt ON form_answers (form_id, receipt) WHERE receipt IS NOT NULL;

-- +goose Down
DROP INDEX form_answers_receipt;
ALTER TABLE form_answers DROP COLUMN receipt;
ALTER TABLE forms DROP COLUMN header_file_id, DROP COLUMN scores_released, DROP COLUMN show_score, DROP COLUMN quiz;

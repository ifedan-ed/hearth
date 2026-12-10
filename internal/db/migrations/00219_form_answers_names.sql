-- +goose Up
-- Who answered, by name, kept with the answer (Maintainer, 2026-12-09:
-- docs/decisions.md, "Forms: a deleted person's answers keep their
-- name"). respondent_id goes NULL when the account is deleted (ON DELETE
-- SET NULL, as before), and the answer stays; the name it had when the
-- answer was given stays with it, so the answers' "Created by" in Tables
-- and its exports still name the person. NULL: nobody signed in answered,
-- or the form was for anyone with the link, which never records a name.
-- Expand only: a new column the previous release neither reads nor
-- writes (its inserts leave it NULL).
ALTER TABLE form_answers ADD COLUMN respondent_name text CHECK (respondent_name IS NULL OR length(respondent_name) BETWEEN 1 AND 128);

-- The answers given so far, from the accounts as they are now (the name
-- a person shows, else their user name). An answer whose account is
-- already gone keeps its name in its row's Respondent column only.
UPDATE form_answers a
SET respondent_name = COALESCE(NULLIF(u.display_name, ''), u.username)
FROM users u
WHERE u.id = a.respondent_id AND a.respondent_name IS NULL;

-- +goose Down
ALTER TABLE form_answers DROP COLUMN respondent_name;

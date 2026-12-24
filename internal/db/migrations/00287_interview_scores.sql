-- +goose Up
-- Interview days' scores (internal/interviews/scores.go): what is judged,
-- each interviewer's sheet on each applicant, and the two switches.

-- criteria: [{"id", "name"}], in order; a mark names its criterion's id.
-- blind: the organiser's table has numbers for names until they are shown.
-- files_hidden: the applications are only for interviewers with sees_file.
-- scoring_closed: sheets are read only.
ALTER TABLE interview_days
    ADD COLUMN criteria jsonb NOT NULL DEFAULT '[{"id": 1, "name": "Communication"}, {"id": 2, "name": "Clinical reasoning"}, {"id": 3, "name": "Teamwork"}, {"id": 4, "name": "Motivation"}]',
    ADD COLUMN blind boolean NOT NULL DEFAULT false,
    ADD COLUMN files_hidden boolean NOT NULL DEFAULT false,
    ADD COLUMN scoring_closed boolean NOT NULL DEFAULT false;

-- blind_no: the applicant's number while names are hidden, given at random.
-- file_id: their application, a PDF in the organiser's Files.
-- sees_file: an interviewer who has it although files_hidden.
ALTER TABLE interview_people
    ADD COLUMN blind_no int,
    ADD COLUMN file_id bigint REFERENCES fs_entries (id) ON DELETE SET NULL,
    ADD COLUMN sees_file boolean NOT NULL DEFAULT false;
CREATE INDEX interview_people_file ON interview_people (file_id) WHERE file_id IS NOT NULL;

-- marks: {"<criterion's id>": 1 to 5}. done: sent; until then only its
-- writer sees it.
CREATE TABLE interview_sheets (
    applicant_id   bigint NOT NULL REFERENCES interview_people (id) ON DELETE CASCADE,
    interviewer_id bigint NOT NULL REFERENCES interview_people (id) ON DELETE CASCADE,
    marks          jsonb NOT NULL DEFAULT '{}',
    notes          text NOT NULL DEFAULT '' CHECK (length(notes) <= 10000),
    done           boolean NOT NULL DEFAULT false,
    PRIMARY KEY (applicant_id, interviewer_id)
);
CREATE INDEX interview_sheets_interviewer ON interview_sheets (interviewer_id);

-- +goose Down
DROP TABLE interview_sheets;
ALTER TABLE interview_people DROP COLUMN blind_no, DROP COLUMN file_id, DROP COLUMN sees_file;
ALTER TABLE interview_days DROP COLUMN criteria, DROP COLUMN blind, DROP COLUMN files_hidden, DROP COLUMN scoring_closed;

-- +goose Up
-- Interview seasons (internal/interviews season.go): interview days that
-- belong together, with one list of applicants for all of them. Expand only.

CREATE TABLE interview_seasons (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id   bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title      text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX interview_seasons_owner ON interview_seasons (owner_id);

-- Somebody on a season's list. declined: they do not come, by their own word
-- or the organiser's.
CREATE TABLE interview_applicants (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    season_id bigint NOT NULL REFERENCES interview_seasons (id) ON DELETE CASCADE,
    name      text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    email     text NOT NULL DEFAULT '' CHECK (length(email) <= 254),
    declined  boolean NOT NULL DEFAULT false
);
CREATE INDEX interview_applicants_season ON interview_applicants (season_id);

ALTER TABLE interview_days ADD COLUMN season_id bigint REFERENCES interview_seasons (id) ON DELETE SET NULL;
CREATE INDEX interview_days_season ON interview_days (season_id) WHERE season_id IS NOT NULL;

-- Which of the list an applicant of a season's day is.
ALTER TABLE interview_people ADD COLUMN applicant_id bigint REFERENCES interview_applicants (id) ON DELETE SET NULL;
CREATE INDEX interview_people_applicant ON interview_people (applicant_id) WHERE applicant_id IS NOT NULL;

-- +goose Down
ALTER TABLE interview_people DROP COLUMN applicant_id;
ALTER TABLE interview_days DROP COLUMN season_id;
DROP TABLE interview_applicants;
DROP TABLE interview_seasons;

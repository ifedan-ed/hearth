-- +goose Up
-- Interview days (internal/interviews; docs/interviews-plan.md): a day's
-- rooms, people and timetable, and the link of each person in it.

-- interview: a call of an interview day. Its people reach it through the
-- day, so the Meetings page's lists leave it out.
ALTER TABLE talk_meetings ADD COLUMN interview boolean NOT NULL DEFAULT false;

-- Times are minutes after midnight in the day's zone.
CREATE TABLE interview_days (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id   bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title      text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    held_on    date NOT NULL,
    zone       text NOT NULL,
    starts     int NOT NULL CHECK (starts BETWEEN 0 AND 1439),
    length     int NOT NULL CHECK (length BETWEEN 5 AND 240),
    gap        int NOT NULL CHECK (gap BETWEEN 0 AND 120),
    -- each: how many interviews an applicant has; 0: one in every room.
    each       int NOT NULL DEFAULT 0 CHECK (each BETWEEN 0 AND 30),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX interview_days_owner ON interview_days (owner_id, held_on);

CREATE TABLE interview_rooms (
    id     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    day_id bigint NOT NULL REFERENCES interview_days (id) ON DELETE CASCADE,
    name   text NOT NULL CHECK (length(name) BETWEEN 1 AND 80)
);
CREATE INDEX interview_rooms_day ON interview_rooms (day_id);

-- What everybody does at one time: a welcome, a break, a social hour.
CREATE TABLE interview_events (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    day_id     bigint NOT NULL REFERENCES interview_days (id) ON DELETE CASCADE,
    title      text NOT NULL CHECK (length(title) BETWEEN 1 AND 120),
    starts     int NOT NULL CHECK (starts BETWEEN 0 AND 1439),
    length     int NOT NULL CHECK (length BETWEEN 5 AND 720),
    who        text NOT NULL CHECK (who IN ('everyone', 'applicants', 'interviewers')),
    -- video: it is held in a call. Its meeting is made by the first to join.
    video      boolean NOT NULL,
    meeting_id bigint REFERENCES talk_meetings (id) ON DELETE SET NULL
);
CREATE INDEX interview_events_day ON interview_events (day_id);
CREATE INDEX interview_events_meeting ON interview_events (meeting_id) WHERE meeting_id IS NOT NULL;

-- An applicant, or (with a room) an interviewer. Their link holds a secret
-- made from this row and link_no; only its SHA-256 is kept.
CREATE TABLE interview_people (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    day_id     bigint NOT NULL REFERENCES interview_days (id) ON DELETE CASCADE,
    room_id    bigint REFERENCES interview_rooms (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    email      text NOT NULL DEFAULT '' CHECK (length(email) <= 254),
    -- out: an applicant who does not come. They keep their row and lose
    -- their places.
    out        boolean NOT NULL DEFAULT false,
    link_no    int NOT NULL DEFAULT 0,
    token_hash bytea,
    sent_at    timestamptz,
    -- undelivered: the mail with the link did not go out.
    undelivered boolean NOT NULL DEFAULT false
);
CREATE INDEX interview_people_day ON interview_people (day_id);
CREATE INDEX interview_people_room ON interview_people (room_id) WHERE room_id IS NOT NULL;
CREATE UNIQUE INDEX interview_people_token ON interview_people (token_hash) WHERE token_hash IS NOT NULL;

-- Conflicts of interest: this applicant never meets this interviewer.
CREATE TABLE interview_apart (
    applicant_id   bigint NOT NULL REFERENCES interview_people (id) ON DELETE CASCADE,
    interviewer_id bigint NOT NULL REFERENCES interview_people (id) ON DELETE CASCADE,
    PRIMARY KEY (applicant_id, interviewer_id)
);
CREATE INDEX interview_apart_interviewer ON interview_apart (interviewer_id);

-- The timetable: who is in a room in a round. fixed: set by hand, and
-- left alone when the timetable is worked out again; without an applicant
-- the place is kept free.
CREATE TABLE interview_places (
    room_id      bigint NOT NULL REFERENCES interview_rooms (id) ON DELETE CASCADE,
    round        int NOT NULL CHECK (round BETWEEN 0 AND 199),
    applicant_id bigint REFERENCES interview_people (id) ON DELETE CASCADE,
    fixed        boolean NOT NULL DEFAULT false,
    -- Each interview has a call of its own, made by the first to join.
    meeting_id   bigint REFERENCES talk_meetings (id) ON DELETE SET NULL,
    PRIMARY KEY (room_id, round)
);
CREATE INDEX interview_places_applicant ON interview_places (applicant_id) WHERE applicant_id IS NOT NULL;
CREATE INDEX interview_places_meeting ON interview_places (meeting_id) WHERE meeting_id IS NOT NULL;

-- +goose Down
DROP TABLE interview_places;
DROP TABLE interview_apart;
DROP TABLE interview_people;
DROP TABLE interview_events;
DROP TABLE interview_rooms;
DROP TABLE interview_days;
ALTER TABLE talk_meetings DROP COLUMN interview;

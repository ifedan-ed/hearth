-- +goose Up
-- Appointments (internal/appointments): booking pages people book a time
-- on without signing in, the bookings made on them, and date polls where
-- people say which proposed times suit them.
--
-- A page's rules (durations, weekly hours, date overrides, buffers,
-- limits, questions, the calendars that make one busy) are one jsonb
-- document: nothing searches by them, the service reads and checks them
-- whole, and a new rule needs no migration.
CREATE TABLE appt_pages (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- The page's address: /p/book/<slug>.
    slug        text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9-]{2,62}$'),
    title       text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    active      boolean NOT NULL DEFAULT true,
    -- Where bookings are written; a deleted calendar leaves the page
    -- unbookable until another is chosen (never a guessed one).
    calendar_id bigint REFERENCES pim_collections (id) ON DELETE SET NULL,
    rules       jsonb NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX appt_pages_owner ON appt_pages (owner_id);
CREATE INDEX appt_pages_calendar ON appt_pages (calendar_id);

-- One booking. The event in the owner's calendar carries event_uid; the
-- booker's links carry a token whose SHA-256 is kept here.
CREATE TABLE appt_bookings (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- A deleted page keeps its bookings (their cancel links still work).
    page_id      bigint REFERENCES appt_pages (id) ON DELETE SET NULL,
    owner_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title        text NOT NULL,
    starts_at    timestamptz NOT NULL,
    ends_at      timestamptz NOT NULL CHECK (ends_at > starts_at),
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    email        text NOT NULL CHECK (length(email) BETWEEN 3 AND 320),
    -- The booker's time zone (IANA), for their mail.
    zone         text NOT NULL,
    answers      jsonb NOT NULL DEFAULT '[]',
    status       text NOT NULL DEFAULT 'booked' CHECK (status IN ('booked', 'cancelled')),
    token_hash   bytea NOT NULL UNIQUE,
    event_uid    text NOT NULL UNIQUE,
    calendar_id  bigint REFERENCES pim_collections (id) ON DELETE SET NULL,
    event_uri    text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    cancelled_at timestamptz
);
CREATE INDEX appt_bookings_page ON appt_bookings (page_id, starts_at);
CREATE INDEX appt_bookings_calendar ON appt_bookings (calendar_id);
-- The overlap check under the owner's lock and the owner's upcoming list.
CREATE INDEX appt_bookings_owner_booked ON appt_bookings (owner_id, starts_at) WHERE status = 'booked';

-- A date poll: times proposed, a link shared, answers by name.
CREATE TABLE appt_polls (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id      bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- The poll's address: /p/poll/<token> (random, not guessable).
    token         text NOT NULL UNIQUE,
    title         text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    description   text NOT NULL DEFAULT '' CHECK (length(description) <= 5000),
    location      text NOT NULL DEFAULT '' CHECK (length(location) <= 2000),
    zone          text NOT NULL,
    calendar_id   bigint REFERENCES pim_collections (id) ON DELETE SET NULL,
    -- The time chosen and the event made from it; closed when set.
    chosen_option bigint,
    event_uid     text NOT NULL DEFAULT '',
    closed_at     timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX appt_polls_owner ON appt_polls (owner_id);
CREATE INDEX appt_polls_calendar ON appt_polls (calendar_id);

CREATE TABLE appt_poll_options (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    poll_id   bigint NOT NULL REFERENCES appt_polls (id) ON DELETE CASCADE,
    starts_at timestamptz NOT NULL,
    ends_at   timestamptz NOT NULL CHECK (ends_at > starts_at),
    UNIQUE (poll_id, starts_at, ends_at)
);

-- One participant's answers: option id to yes, maybe or no.
CREATE TABLE appt_poll_votes (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    poll_id    bigint NOT NULL REFERENCES appt_polls (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    -- Optional: the invitation goes here when the time is chosen.
    email      text NOT NULL DEFAULT '' CHECK (length(email) <= 320),
    answers    jsonb NOT NULL,
    token_hash bytea NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX appt_poll_votes_poll ON appt_poll_votes (poll_id, id);

-- +goose Down
DROP TABLE appt_poll_votes;
DROP TABLE appt_poll_options;
DROP TABLE appt_polls;
DROP TABLE appt_bookings;
DROP TABLE appt_pages;

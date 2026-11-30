-- +goose Up
-- The weekly summary for admins (internal/digest) and the few figures it
-- needs that Hearth did not keep before (internal/stats).

-- The admins' settings, one row, each value explicit and written here so
-- the admin screen shows what is in use: on, Monday at 08:00 UTC, to every
-- admin. weekday is 0 (Sunday) to 6, as Go's time.Weekday.
CREATE TABLE digest_settings (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    enabled    boolean NOT NULL DEFAULT true,
    weekday    int NOT NULL DEFAULT 1 CHECK (weekday BETWEEN 0 AND 6),
    hour       int NOT NULL DEFAULT 8 CHECK (hour BETWEEN 0 AND 23),
    -- An IANA zone name (Europe/Berlin); the day and hour are read in it.
    time_zone  text NOT NULL DEFAULT 'UTC' CHECK (length(time_zone) BETWEEN 1 AND 64),
    -- 'admins': every enabled admin with an email address; 'addresses':
    -- the list below and nobody else.
    send_to    text NOT NULL DEFAULT 'admins' CHECK (send_to IN ('admins', 'addresses')),
    addresses  text[] NOT NULL DEFAULT '{}' CHECK (cardinality(addresses) <= 20),
    -- The scheduled time of the last summary sent, so each is sent once
    -- however many times the hourly job looks.
    last_sent_for timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (send_to = 'admins' OR cardinality(addresses) > 0)
);
INSERT INTO digest_settings DEFAULT VALUES;

-- One row a day (the stats.daily job): the figures a week-on-week change
-- is worked out from. Accounts are the enabled ones, guests included;
-- storage is what the home, team folder and site library storages hold.
CREATE TABLE stats_daily (
    day           date PRIMARY KEY,
    accounts      int NOT NULL,
    storage_bytes bigint NOT NULL
);

-- Request times by day, route pattern and method, added up from every
-- instance's tally (internal/observe) every few minutes. buckets counts
-- requests per time bucket (observe.Buckets, the last one open-ended),
-- not cumulative.
CREATE TABLE stats_routes (
    day      date NOT NULL,
    route    text NOT NULL,
    method   text NOT NULL,
    n        bigint NOT NULL,
    total_ms double precision NOT NULL,
    buckets  bigint[] NOT NULL,
    PRIMARY KEY (day, route, method)
);

-- ERROR lines in the log by day and message (the fixed text of the log
-- call, never its values).
CREATE TABLE stats_errors (
    day date NOT NULL,
    msg text NOT NULL,
    n   bigint NOT NULL,
    PRIMARY KEY (day, msg)
);

-- Each running instance: its build and when it started, refreshed with
-- every flush, so the summary names what is running and for how long.
CREATE TABLE stats_instances (
    worker     text PRIMARY KEY,
    release    text NOT NULL,
    started_at timestamptz NOT NULL,
    seen_at    timestamptz NOT NULL
);

-- The week's counts read these by time.
CREATE INDEX activities_at ON activities (at);
CREATE INDEX shares_created ON shares (created_at);

-- +goose Down
DROP INDEX shares_created;
DROP INDEX activities_at;
DROP TABLE stats_instances, stats_errors, stats_routes, stats_daily, digest_settings;

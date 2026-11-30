-- +goose Up
-- Backups (internal/backup, README "Backups"): the server's own backup,
-- set up by admins in Administration, Backups, and each person's copies of
-- their files to their own storage, in Settings, Backups.

-- The server's backup: one row. The target's plain settings are in
-- params; its secrets, with the restic repositories' passwords, are sealed
-- with the master key (internal/secretbox) in secret_sealed. Times are in
-- JOBS_TIME_ZONE.
CREATE TABLE backup_settings (
    id             boolean PRIMARY KEY DEFAULT true CHECK (id),
    kind           text NOT NULL DEFAULT '' CHECK (kind IN ('', 'local', 's3', 'b2', 'scaleway', 'sftp')),
    params         jsonb NOT NULL DEFAULT '{}',
    secret_sealed  bytea,
    -- The nightly run, and when.
    schedule_on    boolean NOT NULL DEFAULT false,
    hour           smallint NOT NULL DEFAULT 2 CHECK (hour BETWEEN 0 AND 23),
    minute         smallint NOT NULL DEFAULT 30 CHECK (minute BETWEEN 0 AND 59),
    -- Runs kept: the last of each of so many days, weeks, months, years.
    keep_daily     integer NOT NULL DEFAULT 7 CHECK (keep_daily BETWEEN 1 AND 365),
    keep_weekly    integer NOT NULL DEFAULT 4 CHECK (keep_weekly BETWEEN 0 AND 520),
    keep_monthly   integer NOT NULL DEFAULT 12 CHECK (keep_monthly BETWEEN 0 AND 240),
    keep_yearly    integer NOT NULL DEFAULT 3 CHECK (keep_yearly BETWEEN 0 AND 100),
    -- The weekly restore test, and when (0 is Sunday).
    test_on        boolean NOT NULL DEFAULT true,
    test_weekday   smallint NOT NULL DEFAULT 0 CHECK (test_weekday BETWEEN 0 AND 6),
    test_hour      smallint NOT NULL DEFAULT 4 CHECK (test_hour BETWEEN 0 AND 23),
    -- The age public key the master key's copy is encrypted to; '' keeps
    -- no copy (the admin keeps the key elsewhere).
    key_recipient  text NOT NULL DEFAULT '' CHECK (key_recipient = '' OR key_recipient ~ '^age1[02-9ac-hj-np-z]{58}$'),
    -- restic's upload limit in KiB/s; 0 none.
    upload_kib     integer NOT NULL DEFAULT 0 CHECK (upload_kib >= 0),
    -- Personal backups: the hours they run in, and their bandwidth.
    personal_hours text NOT NULL DEFAULT '01:00-07:00' CHECK (personal_hours ~ '^([01][0-9]|2[0-3]):[0-5][0-9]-([01][0-9]|2[0-3]):[0-5][0-9]$'),
    personal_kib   integer NOT NULL DEFAULT 4096 CHECK (personal_kib BETWEEN 64 AND 1048576),
    last_prune_at  timestamptz,
    updated_at     timestamptz NOT NULL DEFAULT now()
);
INSERT INTO backup_settings DEFAULT VALUES;

-- Every backup, restore test and restore, with its report.
CREATE TABLE backup_runs (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind        text NOT NULL CHECK (kind IN ('backup', 'test', 'restore')),
    state       text NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'done', 'failed')),
    -- The restic run id (a backup's, or the one a test or restore read).
    run_ref     text NOT NULL DEFAULT '',
    by_user     bigint REFERENCES users (id) ON DELETE SET NULL,
    started_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    report      jsonb NOT NULL DEFAULT '{}',
    error       text NOT NULL DEFAULT ''
);
CREATE INDEX backup_runs_kind ON backup_runs (kind, started_at DESC);

-- A person's backup of their files to their own storage. The target is an
-- external storage kind (internal/storage/external): plain settings in
-- params, secrets sealed with the master key, bound to the row.
CREATE TABLE personal_backups (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id       bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name          text NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
    kind          text NOT NULL,
    params        jsonb NOT NULL DEFAULT '{}',
    secret_sealed bytea,
    -- Folders of the person's own files ("/Documents"); empty: all of them.
    folders       text[] NOT NULL DEFAULT '{}',
    -- An age public key: every file is written as <name>.age to it.
    age_recipient text NOT NULL DEFAULT '' CHECK (age_recipient = '' OR age_recipient ~ '^age1[02-9ac-hj-np-z]{58}$'),
    -- Files deleted in Hearth are deleted at the target too.
    mirror        boolean NOT NULL DEFAULT false,
    enabled       boolean NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_started  timestamptz,
    last_finished timestamptz,
    last_ok       timestamptz,
    last_error    text NOT NULL DEFAULT '',
    last_report   jsonb NOT NULL DEFAULT '{}',
    -- Runs that failed in a row (the person is told at the third).
    failures      integer NOT NULL DEFAULT 0
);
CREATE INDEX personal_backups_user ON personal_backups (user_id);

-- What each personal backup has written: one row per file, by the file's
-- id, so a renamed file is found and a changed one (a new etag) written
-- again.
CREATE TABLE personal_backup_files (
    backup_id bigint NOT NULL REFERENCES personal_backups (id) ON DELETE CASCADE,
    entry_id  bigint NOT NULL,
    path      text NOT NULL,
    etag      text NOT NULL,
    size      bigint NOT NULL,
    PRIMARY KEY (backup_id, entry_id)
);

-- +goose Down
DROP TABLE personal_backup_files;
DROP TABLE personal_backups;
DROP TABLE backup_runs;
DROP TABLE backup_settings;

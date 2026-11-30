-- +goose Up
-- The virus scan in the background (internal/files checks.go, holds.go,
-- quarantine.go; docs/decisions.md, "The virus scan in the background").

-- How uploads are scanned on this server: one row, the value written here
-- so the admin screen shows what is in use. 'off': not scanned;
-- 'background': accepted at once and checked by a background job, the
-- file held from everyone but its uploader until then; 'strict': scanned
-- before the upload is accepted.
-- max_bytes is the largest file scanned: anything longer is accepted
-- without a scan and usable at once, in every mode (100 MB here; at most
-- the 2,000 MB clamd reads as deploy/clamav sets it).
CREATE TABLE scan_settings (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    mode       text NOT NULL DEFAULT 'background' CHECK (mode IN ('off', 'background', 'strict')),
    max_bytes  bigint NOT NULL DEFAULT 104857600 CHECK (max_bytes BETWEEN 1048576 AND 2097152000),
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO scan_settings DEFAULT VALUES;

-- What clamd said about a content, by its SHA-256, so the same bytes are
-- never sent again (copies, re-uploads, imports, restored versions).
-- db_version is the signature database's version (clamd's daily number)
-- the verdict was given under; limits_hit: clamd stopped at one of its own
-- limits (file size, archive depth, scan time), so it is a verdict on
-- part of the file only, reused under the same database version only.
CREATE TABLE scan_verdicts (
    sha256     bytea PRIMARY KEY CHECK (length(sha256) = 32),
    size       bigint NOT NULL,
    infected   boolean NOT NULL,
    signature  text NOT NULL DEFAULT '',
    limits_hit boolean NOT NULL DEFAULT false,
    db_version int NOT NULL,
    scanned_at timestamptz NOT NULL DEFAULT now(),
    -- The newest file with this content: the rescan goes newest first.
    last_seen  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX scan_verdicts_rescan ON scan_verdicts (db_version, last_seen DESC) WHERE NOT infected;

-- One row per content of a file the scan knows: version_id 0 is the file's
-- current content, any other an old version (file_versions) whose check
-- had not finished when it was replaced. state 'pending': being checked,
-- held from everyone but uploader_id (NULL: an anonymous upload through a
-- link, held from everyone); 'done': checked, sha256 kept so a later
-- signature update can find the file again. gen grows with every new
-- content, so a check that read older bytes cannot settle a newer write.
CREATE SEQUENCE file_scans_gen;
CREATE TABLE file_scans (
    file_id       bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    version_id    bigint NOT NULL DEFAULT 0,
    state         text NOT NULL CHECK (state IN ('pending', 'done')),
    gen           bigint NOT NULL DEFAULT nextval('file_scans_gen'),
    uploader_id   bigint REFERENCES users (id) ON DELETE SET NULL,
    size          bigint NOT NULL DEFAULT 0,
    sha256        bytea CHECK (sha256 IS NULL OR length(sha256) = 32),
    queued_at     timestamptz NOT NULL DEFAULT now(),
    attempts      int NOT NULL DEFAULT 0,
    claimed_until timestamptz,
    checked_at    timestamptz,
    PRIMARY KEY (file_id, version_id)
);
-- The queue: in upload order, small files apart from large ones.
CREATE INDEX file_scans_queue ON file_scans (queued_at, file_id) WHERE state = 'pending';
CREATE INDEX file_scans_sha ON file_scans (sha256) WHERE sha256 IS NOT NULL;

-- Files a scan found infected. The bytes stay where they were for files in
-- Hearth's own store (held from every route by the files service) and are
-- moved to quarantine/<id> in the primary store for external storages.
-- The record outlives the file: where it was, its content, what was
-- found, when. Admins restore (the hold is lifted, or the bytes put back)
-- or delete (the bytes removed for good).
CREATE TABLE quarantine (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    file_id     bigint REFERENCES fs_entries (id) ON DELETE SET NULL,
    version_id  bigint NOT NULL DEFAULT 0,
    storage_key text NOT NULL,
    path        text NOT NULL,
    name        text NOT NULL,
    -- moved: the bytes are at quarantine/<id> in the primary store.
    moved       boolean NOT NULL DEFAULT false,
    owner_id    bigint REFERENCES users (id) ON DELETE SET NULL,
    uploader_id bigint REFERENCES users (id) ON DELETE SET NULL,
    size        bigint NOT NULL,
    sha256      bytea NOT NULL CHECK (length(sha256) = 32),
    signature   text NOT NULL,
    db_version  int NOT NULL,
    -- upload: found by the check after an upload; rescan: a file once
    -- clean, found by newer signatures.
    found_by    text NOT NULL CHECK (found_by IN ('upload', 'rescan')),
    found_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX quarantine_file ON quarantine (file_id, version_id) WHERE file_id IS NOT NULL;

-- +goose Down
DROP TABLE quarantine, file_scans, scan_verdicts, scan_settings;
DROP SEQUENCE file_scans_gen;

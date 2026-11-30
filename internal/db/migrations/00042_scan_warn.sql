-- +goose Up
-- The virus scan warns, it does not hold or quarantine (Maintainer,
-- 2026-11-24: "Just background. If virus detected then warn. That's
-- all."; docs/decisions.md, "The virus scan warns"). A file awaiting its
-- check is everyone's at once; a finding is recorded here, the file stays
-- where it is and readable, and the owner and the admins are told.

-- One row per finding: a content of a file (version_id 0: its current
-- content, else an old version) in which the scan found signature. It
-- goes with the file (a file deleted for good leaves nothing to warn of).
-- dismissed_at: an admin judged it a false alarm (Ignore); the mark goes.
CREATE TABLE scan_findings (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    file_id      bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    version_id   bigint NOT NULL DEFAULT 0,
    sha256       bytea NOT NULL CHECK (length(sha256) = 32),
    signature    text NOT NULL,
    db_version   int NOT NULL,
    -- upload: the check after a write; rescan: newer signatures.
    found_by     text NOT NULL CHECK (found_by IN ('upload', 'rescan')),
    found_at     timestamptz NOT NULL DEFAULT now(),
    dismissed_at timestamptz,
    dismissed_by bigint REFERENCES users (id) ON DELETE SET NULL
);
-- One open finding per content and signature.
CREATE UNIQUE INDEX scan_findings_open ON scan_findings (file_id, version_id, signature) WHERE dismissed_at IS NULL;
CREATE INDEX scan_findings_list ON scan_findings (found_at DESC) WHERE dismissed_at IS NULL;

-- A finding dismissed for a content: rescans that find the same signature
-- in the same bytes do not warn again; a different signature does.
ALTER TABLE scan_verdicts ADD COLUMN dismissed_signature text NOT NULL DEFAULT '';

-- Files held in place by the quarantine become findings, readable again
-- (hearth.example had none when this was written). Files moved out of
-- external storage (moved) have no place left in the tree to warn on;
-- their bytes stay under quarantine/<id> in the primary store for an
-- admin to look at, as before.
INSERT INTO scan_findings (file_id, version_id, sha256, signature, db_version, found_by, found_at)
SELECT file_id, version_id, sha256, signature, db_version, found_by, found_at
FROM quarantine WHERE file_id IS NOT NULL AND NOT moved
ON CONFLICT DO NOTHING;
DROP TABLE quarantine;

-- Who uploaded a content mattered only for the hold.
ALTER TABLE file_scans DROP COLUMN uploader_id;

-- +goose Down
ALTER TABLE file_scans ADD COLUMN uploader_id bigint REFERENCES users (id) ON DELETE SET NULL;
CREATE TABLE quarantine (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    file_id     bigint REFERENCES fs_entries (id) ON DELETE SET NULL,
    version_id  bigint NOT NULL DEFAULT 0,
    storage_key text NOT NULL,
    path        text NOT NULL,
    name        text NOT NULL,
    moved       boolean NOT NULL DEFAULT false,
    owner_id    bigint REFERENCES users (id) ON DELETE SET NULL,
    uploader_id bigint REFERENCES users (id) ON DELETE SET NULL,
    size        bigint NOT NULL,
    sha256      bytea NOT NULL CHECK (length(sha256) = 32),
    signature   text NOT NULL,
    db_version  int NOT NULL,
    found_by    text NOT NULL CHECK (found_by IN ('upload', 'rescan')),
    found_at    timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE scan_verdicts DROP COLUMN dismissed_signature;
DROP TABLE scan_findings;

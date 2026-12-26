-- +goose Up
-- A backup can go to several places (internal/backup place.go). Each has a
-- name, its own repositories and their passwords; the schedule and what is
-- kept stay in backup_settings, for all of them. secret_sealed is sealed as
-- backup_settings' was, so the target there becomes the first place as it is
-- and its repositories go on. backup_settings' kind, params, secret_sealed
-- and last_prune_at are read by the release before this one only.
CREATE TABLE backup_places (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name          text NOT NULL UNIQUE CHECK (length(name) BETWEEN 1 AND 64),
    kind          text NOT NULL CHECK (kind IN ('local', 's3', 'b2', 'scaleway', 'sftp')),
    params        jsonb NOT NULL DEFAULT '{}',
    secret_sealed bytea NOT NULL,
    -- When a backup last went there whole, when the weekly test last read
    -- it, and when forgotten backups' space was last freed there.
    last_ok_at    timestamptz,
    last_test_at  timestamptz,
    last_prune_at timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now()
);

INSERT INTO backup_places (name, kind, params, secret_sealed, last_ok_at, last_prune_at)
SELECT CASE kind WHEN 'local' THEN 'This server' WHEN 's3' THEN 'S3' WHEN 'b2' THEN 'Backblaze B2'
        WHEN 'scaleway' THEN 'Scaleway' ELSE 'SFTP' END,
    kind, params, secret_sealed,
    (SELECT max(started_at) FROM backup_runs WHERE kind IN ('backup', 'mail') AND state = 'done'), last_prune_at
FROM backup_settings WHERE kind <> '' AND secret_sealed IS NOT NULL;

-- A backup's report now says what each place got: the runs so far went to
-- the one there was.
UPDATE backup_runs r SET report = r.report || jsonb_build_object('places', jsonb_build_array(
    (r.report - 'run') || jsonb_build_object('place', coalesce(p.id, 0), 'name', coalesce(p.name, ''), 'error', r.error)))
FROM (SELECT 1) one LEFT JOIN backup_places p ON true
WHERE r.kind IN ('backup', 'mail') AND r.state <> 'running';

-- +goose Down
DROP TABLE backup_places;

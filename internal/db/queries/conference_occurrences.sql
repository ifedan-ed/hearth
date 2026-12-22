-- Every batch takes its leases in one statement, leaving no connection
-- or lock held over HTTP. A worker lost during create cannot prove whether
-- it sent the request. Only an active Teams createOrGet can be replayed.
-- Retain terminal cleanup receipts for the same 30 days as ended links.
-- name: ConferenceClaim :many
WITH expired AS (
    SELECT p.meeting_id FROM conference_occurrences p
    WHERE p.completed_at IS NOT NULL AND p.completed_at < now() - interval '30 days'
    ORDER BY p.completed_at LIMIT 100 FOR UPDATE SKIP LOCKED
), gone AS (
    DELETE FROM conference_occurrences x USING expired e WHERE x.meeting_id = e.meeting_id
), due AS (
    SELECT p.meeting_id, (p.state = 'running' AND p.remote_id = ''
           AND (p.provider <> 'teams' OR p.retired)) AS park
    FROM conference_occurrences p
    WHERE p.due_at IS NOT NULL AND p.due_at <= now()
    ORDER BY p.due_at, p.meeting_id LIMIT sqlc.arg(batch)::int FOR UPDATE SKIP LOCKED
)
UPDATE conference_occurrences o
SET generation = o.generation + 1, attempts = o.attempts + 1,
    state = CASE WHEN d.park THEN 'uncertain' ELSE 'running' END,
    due_at = CASE WHEN NOT d.park THEN now() + interval '90 seconds' END,
    completed_at = CASE WHEN d.park AND o.retired THEN now() END
FROM due d WHERE o.meeting_id = d.meeting_id
RETURNING o.*;

-- The claimed schedule must still be current. A local policy change
-- advances only the invitation revision. Read its current deadline so
-- the worker can defer an expired invitation without making a request.
-- name: ConferenceSchedule :one
SELECT m.title, m.starts_at, m.ends_at, (m.expires_at > clock_timestamp())::boolean AS unexpired
FROM talk_meetings m
JOIN conference_occurrences o ON o.meeting_id = m.id AND NOT o.retired
WHERE m.id = @meeting_id AND m.owner_id = @owner_id
  AND m.conference_provider = @provider::text AND m.conference_connection_id = @connection_id::text
  AND o.revision = @revision::bigint AND m.conference_revision >= o.revision
  AND m.ended_at IS NULL AND m.room_id IS NOT NULL AND m.ends_at IS NOT NULL AND m.expires_at IS NOT NULL;

-- A newer revision may be waiting on this reply. Save the original ID
-- even then, and wake its update or cancellation. Never release a newly
-- created room twice. A retired row keeps no guest link. The state written
-- (and whether the meeting was retired meanwhile) tells the worker whether
-- the organiser must hear of a failure; no row: the lease was lost.
-- name: ConferenceComplete :one
UPDATE conference_occurrences o
SET remote_id = @remote_id, applied_revision = @applied_revision,
    guest_sealed = CASE WHEN NOT o.retired THEN sqlc.narg(guest_sealed)::bytea END,
    state = CASE
        WHEN @result::text = 'uncertain' AND (NOT o.retired OR @remote_id = '') THEN 'uncertain'
        WHEN o.revision <> @revision THEN 'pending'
        ELSE @result::text END,
    due_at = CASE
        WHEN @result::text = 'uncertain' AND o.retired AND @remote_id = '' THEN NULL
        WHEN @delay_seconds::int >= 0 THEN now() + make_interval(secs => @delay_seconds::int)
        WHEN o.revision <> @revision AND (@result::text <> 'uncertain' OR o.retired) THEN now() END,
    completed_at = CASE WHEN o.retired AND
        ((o.revision = @revision AND @delay_seconds::int < 0) OR (@result::text = 'uncertain' AND @remote_id = ''))
        THEN now() END
WHERE o.meeting_id = @meeting_id AND o.generation = @generation AND o.state = 'running'
  AND o.owner_id = @owner_id AND o.provider = @provider AND o.connection_id = @connection_id
RETURNING o.state, o.retired;

-- One indexed read, with no credential columns. The caller has already
-- checked the visitor and lobby for this exact version of the invitation.
-- A replaced or disconnected grant cannot hand out the previous link.
-- A policy edit must also invalidate the previous admission even when
-- the provider's resource and its encrypted receipt are unchanged.
-- name: ConferenceAccess :one
SELECT o.state, o.revision AS schedule_revision, o.applied_revision, o.remote_id, o.guest_sealed,
       c.registration, c.status, c.updated_at
FROM conference_occurrences o
JOIN talk_meetings m ON m.id = o.meeting_id AND m.owner_id = o.owner_id
    AND m.conference_provider = o.provider AND m.conference_connection_id = o.connection_id
    AND m.conference_revision >= o.revision
JOIN conference_connections c ON c.id = o.connection_id AND c.user_id = o.owner_id AND c.provider = o.provider
JOIN users u ON u.id = o.owner_id
WHERE o.meeting_id = @meeting_id AND m.conference_revision = @revision::bigint AND o.owner_id = @owner_id
  AND o.provider = @provider AND o.connection_id = @connection_id AND NOT o.retired
  AND m.ended_at IS NULL AND m.room_id IS NOT NULL AND m.ends_at IS NOT NULL AND m.expires_at > clock_timestamp()
  AND u.kind = 'user' AND u.disabled_at IS NULL;

-- Reserve before any network call. The lease exceeds the whole join
-- deadline, so an abandoned first join can be reaped even after a crash.
-- A second visitor failing to join an active session must not close it.
-- name: PlugnmeetReserve :one
INSERT INTO plugnmeet_cleanup AS c (room_id, connection_id, due_at, verify_after)
VALUES (@room_id, @connection_id, least(@expires_at::timestamptz, now() + interval '2 minutes'),
        now() + interval '2 minutes')
ON CONFLICT (room_id) DO UPDATE SET
    due_at = CASE WHEN c.issued_sid IS NULL OR c.issued_sid = @ended_sid::text
                  THEN EXCLUDED.due_at ELSE c.due_at END,
    issued_sid = nullif(c.issued_sid, @ended_sid::text),
    verify_after = EXCLUDED.verify_after, completed_at = NULL
WHERE c.connection_id = EXCLUDED.connection_id AND NOT c.retired AND NOT c.closing
RETURNING c.generation;

-- A room created after cancellation needs closing, never a join token.
-- name: PlugnmeetStillOpening :one
SELECT EXISTS (
    SELECT 1 FROM plugnmeet_cleanup c
    WHERE c.room_id = @room_id AND c.connection_id = @connection_id AND c.generation = @generation
      AND NOT c.retired AND NOT c.closing AND c.due_at > now()
);

-- The last step before redirect. A retired or already claimed room
-- cannot hand out the token obtained during a concurrent cancellation.
-- name: PlugnmeetIssued :execrows
UPDATE plugnmeet_cleanup c SET issued_sid = r.sid, due_at = r.expires_at
FROM plugnmeet_rooms r
WHERE c.room_id = @room_id AND c.connection_id = @connection_id
  AND c.generation = @generation AND NOT c.retired AND NOT c.closing
  AND r.room_id = c.room_id AND r.connection_id = c.connection_id
  AND r.sid = @sid AND r.expires_at > now()
  AND NOT EXISTS (SELECT 1 FROM plugnmeet_ends e WHERE e.room_id = r.room_id AND e.sid = r.sid);

-- A create can return after an earlier teardown saw no room. Recheck
-- immediately, even if a worker is still acknowledging that earlier call.
-- If the provider reopened a session without an end notification, an
-- unissued replacement is abandoned too. Preserve concurrent issuances.
-- name: PlugnmeetAborted :exec
UPDATE plugnmeet_cleanup c SET issued_sid = NULL, completed_at = NULL,
    due_at = CASE WHEN c.retired THEN now() ELSE least(c.due_at, c.verify_after) END,
    generation = CASE WHEN c.retired THEN c.generation + 1 ELSE c.generation END,
    closing = false
WHERE c.room_id = @room_id AND c.connection_id = @connection_id AND
    (c.retired OR (NOT c.closing AND c.generation = @generation AND c.issued_sid <> @sid::text
     AND EXISTS (SELECT 1 FROM plugnmeet_rooms r WHERE r.room_id = c.room_id
                  AND r.connection_id = c.connection_id AND r.sid = @sid::text)));

-- Claim a small batch in one statement. The HTTP calls run after commit.
-- A failed worker leaves a bounded lease, never an unclaimable room.
-- name: PlugnmeetClaimCleanup :many
WITH due AS (
    SELECT p.room_id FROM plugnmeet_cleanup p
    WHERE p.connection_id = @connection_id AND p.due_at IS NOT NULL AND p.due_at <= now()
    ORDER BY p.due_at, p.room_id LIMIT 8 FOR UPDATE SKIP LOCKED
)
UPDATE plugnmeet_cleanup c
SET closing = true, generation = c.generation + 1, due_at = now() + interval '2 minutes'
FROM due d WHERE c.room_id = d.room_id
RETURNING c.room_id, c.generation;

-- A provider may finish creating the room after an interrupted HTTP
-- request. Recheck a retired or expired room after its join lease ends.
-- name: PlugnmeetCleanupDone :exec
UPDATE plugnmeet_cleanup c SET closing = false, issued_sid = NULL,
    due_at = CASE WHEN c.verify_after > now() THEN c.verify_after END,
    completed_at = CASE WHEN c.verify_after > now() THEN NULL ELSE now() END
WHERE c.room_id = @room_id AND c.connection_id = @connection_id AND c.generation = @generation AND c.closing;

-- Never drop an outstanding teardown, even if that connection is offline.
-- name: PlugnmeetPurgeCleanup :exec
DELETE FROM plugnmeet_cleanup c WHERE c.room_id IN (
    SELECT p.room_id FROM plugnmeet_cleanup p
    WHERE p.completed_at IS NOT NULL AND p.completed_at < now() - interval '30 days'
    ORDER BY p.completed_at LIMIT 1000
) AND c.completed_at IS NOT NULL AND c.completed_at < now() - interval '30 days';

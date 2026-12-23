-- The callback rechecks the visitor's session and lobby decision. Check
-- the live revision and active accounts as well, including the guest's
-- link to this particular meeting. The host's name always comes from users.
-- name: BigBlueButtonAdmission :one
SELECT coalesce(nullif(v.display_name, ''), v.username, g.name, '')::text AS participant_name
FROM talk_meetings m
JOIN users o ON o.id = m.owner_id AND o.kind = 'user' AND o.disabled_at IS NULL
LEFT JOIN users v ON v.id = @visitor::bigint AND v.disabled_at IS NULL
LEFT JOIN talk_guests g ON g.id = @guest::bigint AND g.room_id = m.room_id AND g.link = m.token
WHERE m.bigbluebutton_room_id IS NOT NULL AND m.bigbluebutton_room_id = @room_id::text
  AND m.bigbluebutton_connection_id = @connection_id::text AND m.owner_id = @owner_id
  AND m.plugnmeet_connection_id IS NULL AND m.conference_provider IS NULL
  AND m.room_id IS NOT NULL AND m.ended_at IS NULL AND m.ends_at > m.starts_at
  AND m.title = @title AND m.expires_at = @expires_at::timestamptz AND m.expires_at > now()
  AND ((@visitor::bigint > 0 AND v.id IS NOT NULL) OR (@guest::bigint > 0 AND g.id IS NOT NULL));

-- The entire visit has a shorter deadline than this opening lease. A
-- failed visitor to a room already in use must leave its expiry alone.
-- name: BigBlueButtonReserve :one
INSERT INTO bigbluebutton_cleanup AS c (room_id, connection_id, participant_limit, due_at, verify_after, recording, owner_id, meeting_id)
SELECT @room_id::text, @connection_id::text, @participant_limit::integer,
       least(m.expires_at, now() + interval '2 minutes'), now() + interval '2 minutes', m.bigbluebutton_recording, m.owner_id, m.id
FROM talk_meetings m
WHERE m.bigbluebutton_room_id IS NOT NULL AND m.bigbluebutton_room_id = @room_id::text
  AND m.bigbluebutton_connection_id = @connection_id::text AND m.owner_id = @owner_id
  AND m.room_id IS NOT NULL AND m.ended_at IS NULL
  AND m.expires_at = @expires_at::timestamptz AND m.expires_at > now()
  AND m.bigbluebutton_recording = @recording::boolean
FOR SHARE OF m
ON CONFLICT (room_id) DO UPDATE SET
    due_at = CASE WHEN c.issued THEN c.due_at ELSE EXCLUDED.due_at END,
    verify_after = EXCLUDED.verify_after, completed_at = NULL
WHERE c.connection_id = EXCLUDED.connection_id AND c.participant_limit = EXCLUDED.participant_limit
  AND c.recording = EXCLUDED.recording
  AND NOT c.retired AND NOT c.closing
RETURNING c.generation, c.session_id, c.create_time;

-- Only an explicit provider report of absence can release a previous
-- binding. Replace the short lease before a fresh create can escape.
-- name: BigBlueButtonReopen :one
UPDATE bigbluebutton_cleanup AS c SET session_id = '', create_time = 0, issued = false,
    generation = generation + 1, due_at = least(@expires_at::timestamptz, now() + interval '2 minutes'),
    verify_after = now() + interval '2 minutes'
WHERE c.room_id = @room_id AND c.connection_id = @connection_id AND c.generation = @generation
  AND c.session_id = @session_id AND c.create_time = @create_time
  AND NOT c.retired AND NOT c.closing AND c.due_at > now() AND @expires_at::timestamptz > now()
RETURNING c.generation;

-- Concurrent observations must agree on both parts of the identity.
-- name: BigBlueButtonBind :execrows
UPDATE bigbluebutton_cleanup AS c SET session_id = @session_id, create_time = @create_time
WHERE c.room_id = @room_id AND c.connection_id = @connection_id AND c.generation = @generation
  AND NOT c.retired AND NOT c.closing AND c.due_at > now()
  AND (c.session_id = '' OR (c.session_id = @session_id AND c.create_time = @create_time));

-- Last check before handing the browser its own short-lived session.
-- name: BigBlueButtonIssued :execrows
UPDATE bigbluebutton_cleanup AS c SET issued = true, due_at = @expires_at::timestamptz
WHERE c.room_id = @room_id AND c.connection_id = @connection_id AND c.generation = @generation
  AND c.session_id = @session_id AND c.create_time = @create_time
  AND NOT c.retired AND NOT c.closing AND c.due_at > now() AND @expires_at::timestamptz > now();

-- The statement commits before any provider I/O. Other workers skip
-- locked rooms. Failure leaves a short lease and no unbounded retry loop.
-- name: BigBlueButtonClaimCleanup :many
WITH due AS (
    SELECT p.room_id FROM bigbluebutton_cleanup p
    WHERE p.connection_id = @connection_id AND p.due_at IS NOT NULL AND p.due_at <= now()
    ORDER BY p.due_at, p.room_id LIMIT 8 FOR UPDATE SKIP LOCKED
)
UPDATE bigbluebutton_cleanup c SET closing = true, generation = c.generation + 1,
    due_at = now() + interval '2 minutes'
FROM due d WHERE c.room_id = d.room_id
RETURNING c.room_id, c.generation, c.session_id, c.create_time;

-- An interrupted create can arrive after the first end request. Check
-- again after the opening lease before marking the receipt complete.
-- Keep a known identity through that last check to avoid ending a
-- different session the provider put under the same external room.
-- name: BigBlueButtonCleanupDone :exec
UPDATE bigbluebutton_cleanup c SET closing = false, issued = false,
    session_id = CASE WHEN c.verify_after > now() THEN c.session_id ELSE '' END,
    create_time = CASE WHEN c.verify_after > now() THEN c.create_time ELSE 0 END,
    due_at = CASE WHEN c.verify_after > now() THEN c.verify_after END,
    completed_at = CASE WHEN c.verify_after > now() THEN NULL ELSE now() END
WHERE c.room_id = @room_id AND c.connection_id = @connection_id AND c.generation = @generation AND c.closing;

-- Never age out a pending end, even if its server is no longer configured.
-- name: BigBlueButtonPurgeCleanup :exec
DELETE FROM bigbluebutton_cleanup c WHERE c.room_id IN (
    SELECT p.room_id FROM bigbluebutton_cleanup p
    WHERE p.completed_at IS NOT NULL AND p.completed_at < now() - interval '30 days'
    ORDER BY p.completed_at LIMIT 1000
) AND c.completed_at IS NOT NULL AND c.completed_at < now() - interval '30 days';

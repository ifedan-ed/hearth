-- An inactive organiser or visitor cannot issue a token. Only an active
-- member can be a host. Never let a different connection, owner or
-- policy adopt a previously bound room, even after its session ends.
-- name: PlugnmeetAdmission :one
SELECT coalesce(nullif(v.display_name, ''), v.username, '')::text AS account_name,
       coalesce(v.kind = 'user', false)::boolean AS member,
       coalesce(r.sid, '')::text AS previous_sid, (e.room_id IS NOT NULL)::boolean AS ended
FROM users o
LEFT JOIN users v ON v.id = @visitor::bigint
LEFT JOIN plugnmeet_rooms r ON r.room_id = @room_id
LEFT JOIN plugnmeet_ends e ON e.room_id = r.room_id AND e.sid = r.sid
WHERE o.id = @owner_id AND o.kind = 'user' AND o.disabled_at IS NULL
  AND (@visitor::bigint = 0 OR (v.id IS NOT NULL AND v.disabled_at IS NULL))
  AND @expires_at::timestamptz > now()
  AND (r.room_id IS NULL OR (r.connection_id = @connection_id AND r.owner_id = o.id
       AND r.policy = @policy AND r.expires_at = @expires_at::timestamptz));

-- Only the session we looked up can replace what we saw before the call.
-- Concurrent observations of the same session agree. Another observer
-- that has already advanced the session wins over a slow, stale response.
-- name: PlugnmeetBind :one
INSERT INTO plugnmeet_rooms AS r (room_id, connection_id, owner_id, policy, expires_at, sid, meeting_id)
SELECT @room_id::text, @connection_id::text, u.id, @policy::text, @expires_at::timestamptz, @sid::text, sqlc.narg(meeting_id)::bigint
FROM users u
WHERE u.id = @owner_id AND u.kind = 'user' AND u.disabled_at IS NULL
  AND @expires_at::timestamptz > now()
ON CONFLICT (room_id) DO UPDATE SET sid = EXCLUDED.sid
WHERE r.connection_id = EXCLUDED.connection_id AND r.owner_id = EXCLUDED.owner_id
  AND r.policy = EXCLUDED.policy AND r.expires_at = EXCLUDED.expires_at AND r.expires_at > now()
  AND (r.sid = @previous_sid::text OR r.sid = EXCLUDED.sid)
  AND NOT EXISTS (SELECT 1 FROM plugnmeet_ends e
                  WHERE e.room_id = EXCLUDED.room_id AND e.sid = EXCLUDED.sid)
RETURNING r.room_id;

-- A notification and a new binding serialize on the same row. Its
-- receipt IS the terminal state, so a failed insert loses no transition.
-- Neither unknown rooms nor late events for replaced sessions leave rows.
-- name: PlugnmeetEnd :execrows
INSERT INTO plugnmeet_ends (connection_id, event_id, room_id, sid)
SELECT r.connection_id, @event_id::text, r.room_id, r.sid
FROM plugnmeet_rooms r
WHERE r.connection_id = @connection_id AND r.room_id = @room_id AND r.sid = @sid
  AND r.expires_at > now()
FOR UPDATE OF r
ON CONFLICT DO NOTHING;

-- Bound what the receiver retains, including when a meeting expired
-- without ever receiving its last provider callback.
-- name: PlugnmeetForget :exec
DELETE FROM plugnmeet_rooms WHERE room_id IN (
    SELECT room_id FROM plugnmeet_rooms WHERE expires_at < now() - interval '30 days'
    ORDER BY expires_at LIMIT 1000
);

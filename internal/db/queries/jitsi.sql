-- Jitsi meetings (internal/jitsi). Jitsi keeps no session Hearth must
-- open or close: the admission is the one read.

-- The join rechecks the visitor's session and lobby decision. Check the
-- live revision and active accounts as well, including the guest's link
-- to this particular meeting. The host's name always comes from users.
-- name: JitsiAdmission :one
SELECT coalesce(nullif(v.display_name, ''), v.username, g.name, '')::text AS participant_name
FROM talk_meetings m
JOIN users o ON o.id = m.owner_id AND o.kind = 'user' AND o.disabled_at IS NULL
LEFT JOIN users v ON v.id = @visitor::bigint AND v.disabled_at IS NULL
LEFT JOIN talk_guests g ON g.id = @guest::bigint AND g.room_id = m.room_id AND g.link = m.token
WHERE m.jitsi_room_id IS NOT NULL AND m.jitsi_room_id = @room_id::text
  AND m.jitsi_connection_id = @connection_id::text AND m.owner_id = @owner_id
  AND m.plugnmeet_connection_id IS NULL AND m.conference_provider IS NULL AND m.bigbluebutton_connection_id IS NULL
  AND m.room_id IS NOT NULL AND m.ended_at IS NULL AND m.ends_at > m.starts_at
  AND m.title = @title AND m.expires_at = @expires_at::timestamptz AND m.expires_at > now()
  AND ((@visitor::bigint > 0 AND v.id IS NOT NULL) OR (@guest::bigint > 0 AND g.id IS NOT NULL));

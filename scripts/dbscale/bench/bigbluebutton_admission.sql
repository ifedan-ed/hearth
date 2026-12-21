-- BigBlueButtonAdmission after bigbluebutton.sql, with the current
-- invitation's owner, title and expiry as supplied by the caller.
\set n random(1, 5000)
\set u random(1, 200)
WITH invitation AS (
    SELECT title, owner_id, expires_at FROM talk_meetings WHERE token = 'b' || lpad(:n::text, 21, '0')
)
  SELECT coalesce(nullif(v.display_name, ''), v.username, g.name, '')::text AS participant_name
FROM invitation i JOIN talk_meetings m ON m.bigbluebutton_room_id = lpad(to_hex(:n::integer), 32, '0')
JOIN users o ON o.id = m.owner_id AND o.kind = 'user' AND o.disabled_at IS NULL
LEFT JOIN users v ON v.id = :u::bigint AND v.disabled_at IS NULL
LEFT JOIN talk_guests g ON g.id = 0 AND g.room_id = m.room_id AND g.link = m.token
WHERE m.bigbluebutton_room_id IS NOT NULL AND m.bigbluebutton_connection_id = repeat('a', 64) AND m.owner_id = i.owner_id
  AND m.plugnmeet_connection_id IS NULL AND m.conference_provider IS NULL
  AND m.room_id IS NOT NULL AND m.ended_at IS NULL AND m.ends_at > m.starts_at
  AND m.title = i.title AND m.expires_at = i.expires_at AND m.expires_at > now() AND v.id IS NOT NULL;

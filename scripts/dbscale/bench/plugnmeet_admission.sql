-- PlugnmeetAdmission after plugnmeet.sql. The invitation supplies the
-- exact expiry, owner, connection and room id for this visitor.
\set n random(1, 4000)
\set u random(1, 200)
WITH invitation AS (
    SELECT owner_id, expires_at, plugnmeet_room_id AS room_id, plugnmeet_connection_id AS connection_id
    FROM talk_meetings WHERE token = 'm' || lpad(:n::text, 21, '0')
)
  SELECT coalesce(nullif(v.display_name, ''), v.username, '')::text AS account_name,
       coalesce(v.kind = 'user', false)::boolean AS member,
       coalesce(r.sid, '')::text AS previous_sid, (e.room_id IS NOT NULL)::boolean AS ended
FROM invitation i JOIN users o ON o.id = i.owner_id
LEFT JOIN users v ON v.id = :u::bigint
LEFT JOIN plugnmeet_rooms r ON r.room_id = i.room_id
LEFT JOIN plugnmeet_ends e ON e.room_id = r.room_id AND e.sid = r.sid
WHERE o.kind = 'user' AND o.disabled_at IS NULL
  AND (:u::bigint = 0 OR (v.id IS NOT NULL AND v.disabled_at IS NULL))
  AND i.expires_at > now()
  AND (r.room_id IS NULL OR (r.connection_id = i.connection_id AND r.owner_id = o.id
       AND r.policy = 'meeting/100/false' AND r.expires_at = i.expires_at));

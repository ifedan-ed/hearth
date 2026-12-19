-- TalkMeetingByToken after plugnmeet.sql. Every meeting page poll and
-- each fresh join check resolves this public token to a private room.
\set n random(1, 5000)
SELECT m.*, coalesce(u.display_name,'')::text AS owner_display,
       coalesce(u.username,'')::text AS owner_username
FROM talk_meetings m LEFT JOIN users u ON u.id = m.owner_id
WHERE m.token = 'm' || lpad(:n::text, 21, '0');

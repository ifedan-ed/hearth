-- ConferenceForMeeting on a recorded Zoom connection in the scale fixture.
\set u random(1, 200)
SELECT c.* FROM conference_connections c JOIN users u ON u.id = c.user_id
WHERE c.id = 'z' || lpad(:u::text, 42, '0') AND c.user_id = :u::bigint AND c.provider = 'zoom'
  AND c.registration = repeat('r', 43) AND u.kind = 'user' AND u.disabled_at IS NULL;

-- ConferenceSchedule after conference_occurrences.sql on a fresh scale database.
SELECT id AS m FROM talk_meetings WHERE token='q000000000000000000001' \gset
SELECT m.title, m.starts_at, m.ends_at
FROM talk_meetings m
WHERE m.id = :m AND m.owner_id = 1
  AND m.conference_provider = 'zoom'::text AND m.conference_connection_id = ('z' || lpad('1',42,'0'))::text
  AND m.conference_revision = 1::bigint AND m.ended_at IS NULL AND m.room_id IS NOT NULL
  AND m.ends_at IS NOT NULL AND m.expires_at > now();

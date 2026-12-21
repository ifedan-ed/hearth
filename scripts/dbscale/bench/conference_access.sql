-- ConferenceAccess after conference_occurrences.sql on a fresh scale database.
SELECT id AS m FROM talk_meetings WHERE token='q000000000000000000001' \gset
SELECT o.state, o.applied_revision, o.remote_id, o.guest_sealed,
       c.registration, c.status, c.updated_at
FROM conference_occurrences o
JOIN talk_meetings m ON m.id = o.meeting_id AND m.owner_id = o.owner_id
    AND m.conference_provider = o.provider AND m.conference_connection_id = o.connection_id
    AND m.conference_revision = o.revision
JOIN conference_connections c ON c.id = o.connection_id AND c.user_id = o.owner_id AND c.provider = o.provider
JOIN users u ON u.id = o.owner_id
WHERE o.meeting_id = :m AND o.revision = 1 AND o.owner_id = 1
  AND o.provider = 'zoom' AND o.connection_id = ('z' || lpad('1',42,'0')) AND NOT o.retired
  AND m.ended_at IS NULL AND m.room_id IS NOT NULL AND m.ends_at IS NOT NULL AND m.expires_at > now()
  AND u.kind = 'user' AND u.disabled_at IS NULL;

-- How long meetings may last (internal/quota meetings.go; migration
-- 00310), beside the storage quotas' statements (quota.sql).

-- What decides each person's limit. The columns are QuotaInputs', by name
-- and type, so the same rule reads both.
-- name: MeetingLimitInputs :many
SELECT u.id,
       u.meeting_minutes AS own,
       coalesce(array_agg(g.meeting_minutes ORDER BY g.id) FILTER (WHERE g.meeting_minutes IS NOT NULL), '{}')::bigint[] AS group_quotas,
       coalesce(array_agg(g.name ORDER BY g.id) FILTER (WHERE g.meeting_minutes IS NOT NULL), '{}')::text[] AS group_names,
       (SELECT s.minutes FROM meeting_limit s WHERE s.id) AS default_quota
FROM users u
LEFT JOIN group_members m ON m.user_id = u.id
LEFT JOIN groups g ON g.id = m.group_id
WHERE u.id = ANY(sqlc.arg(ids)::bigint[])
GROUP BY u.id;

-- The site's limit; no row (an emptied test database) reads as none.
-- name: SiteMeetingLimit :many
SELECT minutes FROM meeting_limit WHERE id;

-- name: SetSiteMeetingLimit :exec
INSERT INTO meeting_limit (minutes) VALUES ($1)
ON CONFLICT (id) DO UPDATE SET minutes = EXCLUDED.minutes, updated_at = now();

-- name: SetGroupMeetingLimit :one
UPDATE groups SET meeting_minutes = $2 WHERE id = $1 RETURNING name;

-- name: SetUserMeetingLimit :one
UPDATE users SET meeting_minutes = $2 WHERE id = $1 AND kind <> 'remote' RETURNING username;

-- The meetings' calls going on (the ending job, each minute), with whose
-- limit holds: the live calls' index. Not an interview's: its day sets
-- its times.
-- name: TalkMeetingCallsOn :many
SELECT c.id, c.started_at, m.owner_id FROM talk_calls c
JOIN talk_meetings m ON m.room_id = c.room_id
WHERE c.ended_at IS NULL AND NOT m.interview;

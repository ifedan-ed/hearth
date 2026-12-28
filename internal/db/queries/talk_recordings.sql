-- Recordings of Talk's calls (internal/talk recording.go). Once finished
-- they are saved, retried and forgotten by plugnmeet_recordings.sql.

-- Held while a recording is counted and noted, so two started at the same
-- moment cannot both take the last place.
-- name: TalkRecordingLock :exec
SELECT pg_advisory_xact_lock(hashtext('hearth-talk-recordings'));

-- The recordings going on now, for the limit.
-- name: TalkRecordingsOn :one
SELECT count(*) FROM talk_recordings r JOIN talk_calls c ON c.id = r.call_id AND c.ended_at IS NULL WHERE r.stopped_at IS NULL;

-- name: TalkRecordingOn :one
SELECT * FROM talk_recordings WHERE call_id = $1 AND stopped_at IS NULL;

-- name: TalkRecordingStart :one
INSERT INTO talk_recordings (call_id, chat_id, meeting_id, owner_id, title)
VALUES (@call_id, @chat_id, @meeting_id, @owner_id, @title)
RETURNING id;

-- The recorder has taken it.
-- name: TalkRecordingStarted :exec
UPDATE talk_recordings SET egress_id = @egress_id WHERE id = @id;

-- The recorder never took it: there is nothing to save.
-- name: TalkRecordingDrop :exec
DELETE FROM talk_recordings WHERE id = $1;

-- Stopped by a host. The end of its call stops one without this.
-- name: TalkRecordingStop :one
UPDATE talk_recordings SET stopped_at = now() WHERE call_id = $1 AND stopped_at IS NULL RETURNING *;

-- Those the job asks the recorder about. over: stopped, or the call ended.
-- name: TalkRecordingsOpen :many
SELECT sqlc.embed(r), (r.stopped_at IS NOT NULL OR NOT EXISTS (
    SELECT FROM talk_calls c WHERE c.id = r.call_id AND c.ended_at IS NULL))::boolean AS over
FROM talk_recordings r WHERE NOT r.done ORDER BY r.id LIMIT 50;

-- Over without a file.
-- name: TalkRecordingDone :exec
UPDATE talk_recordings SET done = true, stopped_at = coalesce(stopped_at, now()) WHERE id = $1;

-- The file is there: next, into its owner's Files. The room is the chat
-- the video is linked in ('': a meeting's).
-- name: TalkRecordingFound :exec
WITH d AS (
    UPDATE talk_recordings SET done = true, stopped_at = coalesce(stopped_at, now()) WHERE talk_recordings.id = $1 AND NOT talk_recordings.done RETURNING *
)
INSERT INTO plugnmeet_recordings (connection_id, record_id, room_id, owner_id, meeting_id, title, recorded_at)
SELECT 'talk', d.id::text, coalesce(d.chat_id::text, ''), d.owner_id, m.id, d.title, d.started_at
FROM d LEFT JOIN talk_meetings m ON m.id = d.meeting_id AND m.owner_id = d.owner_id
ON CONFLICT DO NOTHING;

-- Nothing left to do with them, a month on.
-- name: TalkForgetRecordings :exec
DELETE FROM talk_recordings WHERE done AND started_at < now() - interval '30 days';

-- A call notice in a Standard chat, which holds the call's media key in
-- the clear (docs/talk-format.md, "Calls").
-- name: TalkCallNoticeBody :one
SELECT m.body FROM talk_messages m JOIN talk_rooms r ON r.id = m.room_id
WHERE m.room_id = $1 AND m.seq = $2 AND m.kind = 5 AND r.standard;

-- The recorded call, by its id alone (the recorder's token names it).
-- name: TalkCall :one
SELECT * FROM talk_calls WHERE id = $1;

-- Recordings made in plugNmeet rooms (internal/plugnmeet recordings.go).

-- A recording the provider reports, by its signed notification or by the
-- job's own look. Only a room this connection bound, whose policy allowed
-- recording, gives one; its owner and meeting come from that binding,
-- never from the notification. A repeat changes nothing.
-- name: PlugnmeetRecordingFound :execrows
INSERT INTO plugnmeet_recordings (connection_id, record_id, room_id, owner_id, meeting_id, title, recorded_at)
SELECT r.connection_id, @record_id::text, r.room_id, r.owner_id, m.id, coalesce(m.title, ''), @recorded_at::timestamptz
FROM plugnmeet_rooms r
LEFT JOIN talk_meetings m ON m.id = r.meeting_id AND m.owner_id = r.owner_id
WHERE r.connection_id = @connection_id AND r.room_id = @room_id AND r.policy LIKE '%/true'
ON CONFLICT DO NOTHING;

-- The rooms whose recordings the job asks the provider about, in case a
-- notification was lost: those allowing recording, open or ended in the
-- last two days. Small: a room row exists only once someone joined.
-- name: PlugnmeetRecordingRooms :many
SELECT room_id FROM plugnmeet_rooms
WHERE connection_id = $1 AND policy LIKE '%/true' AND expires_at > now() - interval '2 days'
ORDER BY expires_at DESC LIMIT 50;

-- Claim what is due, a few at a time, and hold each for the job's run:
-- another instance skips it, and a crash lets it come round again.
-- name: PlugnmeetRecordingsDue :many
UPDATE plugnmeet_recordings p SET due_at = now() + interval '45 minutes', attempts = p.attempts + 1
FROM (
    SELECT w.connection_id AS cid, w.record_id AS rid FROM plugnmeet_recordings w
    WHERE w.connection_id = @connection_id::text AND w.due_at IS NOT NULL AND w.due_at <= now()
    ORDER BY w.due_at LIMIT 2
    FOR UPDATE SKIP LOCKED
) d
WHERE p.connection_id = d.cid AND p.record_id = d.rid
RETURNING p.*;

-- The file is in the organiser's Files: next, delete it on the provider.
-- name: PlugnmeetRecordingSaved :exec
UPDATE plugnmeet_recordings SET state = 'saved', file_id = @file_id, file_name = @file_name, attempts = 0, due_at = now()
WHERE connection_id = @connection_id AND record_id = @record_id AND state = 'waiting';

-- The provider no longer has it: nothing left to do.
-- name: PlugnmeetRecordingRemoved :exec
UPDATE plugnmeet_recordings SET removed = true, due_at = NULL
WHERE connection_id = @connection_id AND record_id = @record_id;

-- A try that failed: again later, or given up (failed, kept on the
-- provider for its own clean-up) once give_up is set.
-- name: PlugnmeetRecordingRetry :exec
UPDATE plugnmeet_recordings SET
    state = CASE WHEN @give_up::boolean AND state = 'waiting' THEN 'failed' ELSE state END,
    due_at = CASE WHEN @give_up::boolean THEN NULL ELSE now() + make_interval(secs => @wait::float8) END
WHERE connection_id = @connection_id AND record_id = @record_id;

-- A meeting's saved recordings, for its organiser: newest first.
-- name: PlugnmeetMeetingRecordings :many
SELECT file_id, file_name, recorded_at FROM plugnmeet_recordings
WHERE meeting_id = @meeting_id AND owner_id = @owner_id AND state = 'saved' AND file_id IS NOT NULL
ORDER BY recorded_at DESC LIMIT 50;

-- Rows with nothing left to do whose meeting is gone, a month on.
-- name: PlugnmeetForgetRecordings :exec
DELETE FROM plugnmeet_recordings WHERE (connection_id, record_id) IN (
    SELECT connection_id, record_id FROM plugnmeet_recordings
    WHERE due_at IS NULL AND meeting_id IS NULL AND received_at < now() - interval '30 days'
    LIMIT 1000
);

-- Recordings made in BigBlueButton rooms (internal/bigbluebutton
-- recording.go). Once noted they are saved, retried and forgotten by the
-- queries of plugnmeet_recordings.sql.

-- A recording the provider lists. Only a room this connection opened with
-- recording allowed gives one; its owner and meeting come from the room's
-- receipt. A repeat changes nothing.
-- name: BigBlueButtonRecordingFound :exec
INSERT INTO plugnmeet_recordings (connection_id, record_id, room_id, owner_id, meeting_id, title, recorded_at)
SELECT c.connection_id, @record_id::text, c.room_id, u.id, m.id, coalesce(m.title, ''), @recorded_at::timestamptz
FROM bigbluebutton_cleanup c
JOIN users u ON u.id = c.owner_id
LEFT JOIN talk_meetings m ON m.id = c.meeting_id AND m.owner_id = u.id
WHERE c.connection_id = @connection_id AND c.room_id = @room_id AND c.recording
ON CONFLICT DO NOTHING;

-- The rooms whose recordings the job asks the provider about: those
-- opened with recording allowed, still open or closed in the last two
-- days (a long meeting takes the provider hours). Small: a receipt exists
-- only once someone joined, and the due index is not needed for so few.
-- name: BigBlueButtonRecordingRooms :many
SELECT room_id FROM bigbluebutton_cleanup
WHERE connection_id = $1 AND recording AND (completed_at IS NULL OR completed_at > now() - interval '2 days')
ORDER BY verify_after DESC LIMIT 50;

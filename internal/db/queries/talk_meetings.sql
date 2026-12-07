-- Talk meetings (internal/talk meetings.go): a Standard room of kind
-- "meeting" with no members, reached by its link's token.

-- A meeting's room: Standard, no members, never rotated (it has no keys).
-- name: TalkCreateMeetingRoom :one
INSERT INTO talk_rooms (kind, name, created_by, members, standard, rotate) VALUES ('meeting', @name, @created_by, 0, true, false) RETURNING id;

-- name: TalkCreateMeeting :one
INSERT INTO talk_meetings (token, room_id, owner_id, title, starts_at, ends_at, expires_at)
VALUES (@token, @room_id, @owner_id, @title, @starts_at, sqlc.narg(ends_at), sqlc.narg(expires_at))
RETURNING *;

-- name: TalkMeetingByToken :one
SELECT m.*, coalesce(u.display_name, '')::text AS owner_display, coalesce(u.username, '')::text AS owner_username
FROM talk_meetings m LEFT JOIN users u ON u.id = m.owner_id
WHERE m.token = $1;

-- The event moved (or its title changed): its times, and when the link
-- stops. The organiser's own time stays unless the event now starts after
-- it, when the default (the end and an hour) takes its place. Only the
-- organiser's own, open meeting.
-- name: TalkScheduleMeeting :one
UPDATE talk_meetings SET title = @title, starts_at = @starts_at, ends_at = sqlc.narg(ends_at),
    until_at = CASE WHEN until_at IS NOT NULL AND until_at > @starts_at THEN until_at END,
    expires_at = CASE WHEN until_at IS NOT NULL AND until_at > @starts_at THEN until_at
        ELSE sqlc.narg(ends_at)::timestamptz + make_interval(secs => @grace::float8) END
WHERE token = @token AND owner_id = @owner_id AND ended_at IS NULL
RETURNING *;

-- The organiser's own time for the link to stop (NULL: back to the
-- default, the end and the grace).
-- name: TalkMeetingUntil :one
UPDATE talk_meetings SET until_at = sqlc.narg(until_at),
    expires_at = coalesce(sqlc.narg(until_at)::timestamptz, ends_at + make_interval(secs => @grace::float8))
WHERE token = @token AND owner_id = @owner_id AND ended_at IS NULL
RETURNING *;

-- Ending: the row says it ended and lets go of its room, which the caller
-- deletes in the same transaction. Gives the room (NULL: ended already).
-- name: TalkEndMeeting :one
WITH was AS (SELECT id, room_id FROM talk_meetings WHERE talk_meetings.id = @id AND ended_at IS NULL FOR UPDATE)
UPDATE talk_meetings m SET ended_at = now(), room_id = NULL FROM was WHERE m.id = was.id
RETURNING was.room_id;

-- name: TalkDeleteMeetingRoom :exec
DELETE FROM talk_rooms WHERE id = $1 AND kind = 'meeting';

-- Meetings whose time is up (the ending job, each minute): the due index.
-- name: TalkMeetingsDue :many
SELECT id FROM talk_meetings
WHERE ended_at IS NULL AND expires_at IS NOT NULL AND expires_at <= now()
ORDER BY expires_at LIMIT 200;

-- Ended meetings forgotten after the days kept: the ended index.
-- name: TalkForgetMeetings :execrows
DELETE FROM talk_meetings WHERE ended_at IS NOT NULL AND ended_at < now() - make_interval(days => @days::int);

-- A guest of a meeting by their token, while the meeting is open: the
-- guest came by this meeting's link (talk_guests.link holds its token).
-- name: TalkMeetingGuest :one
SELECT g.id, g.name FROM talk_guests g
JOIN talk_meetings m ON m.room_id = g.room_id AND m.token = g.link
WHERE g.token_hash = @token_hash AND m.token = @meeting AND m.ended_at IS NULL;

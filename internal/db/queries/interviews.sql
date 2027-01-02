-- Interview days (internal/interviews).

-- name: InterviewDaysOf :many
SELECT d.id, d.title, d.held_on, d.zone, d.season_id,
    (SELECT count(*) FROM interview_people p WHERE p.day_id = d.id AND p.room_id IS NULL AND NOT p.out)::int AS applicants,
    (SELECT count(*) FROM interview_people p WHERE p.day_id = d.id AND p.room_id IS NOT NULL)::int AS interviewers
FROM interview_days d WHERE d.owner_id = $1 ORDER BY d.held_on DESC, d.id DESC LIMIT 200;

-- name: InterviewDay :one
SELECT * FROM interview_days WHERE id = $1 AND owner_id = $2;

-- Every change of a day begins here, so two at once follow each other.
-- name: InterviewDayLock :one
SELECT * FROM interview_days WHERE id = $1 AND owner_id = $2 FOR UPDATE;

-- The same for somebody who came by their own link.
-- name: InterviewDayLockAny :one
SELECT * FROM interview_days WHERE id = $1 FOR UPDATE;

-- name: InterviewDayAdd :one
INSERT INTO interview_days (owner_id, title, held_on, zone, starts, length, gap) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: InterviewDaySave :exec
UPDATE interview_days SET title = @title, held_on = @held_on, zone = @zone, starts = @starts, length = @length, gap = @gap, each = @each WHERE id = @id;

-- name: InterviewDayDelete :exec
DELETE FROM interview_days WHERE id = $1;

-- name: InterviewRooms :many
SELECT * FROM interview_rooms WHERE day_id = $1 ORDER BY id;

-- name: InterviewRoomAdd :one
INSERT INTO interview_rooms (day_id, name) VALUES ($1, $2) RETURNING *;

-- name: InterviewRoomSave :execrows
UPDATE interview_rooms SET name = @name WHERE id = @id AND day_id = @day_id;

-- name: InterviewRoomDelete :execrows
DELETE FROM interview_rooms WHERE id = $1 AND day_id = $2;

-- name: InterviewEvents :many
SELECT * FROM interview_events WHERE day_id = $1 ORDER BY starts, id;

-- name: InterviewEventAdd :exec
INSERT INTO interview_events (day_id, title, starts, length, who, video, quiet) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: InterviewEventSave :execrows
UPDATE interview_events SET title = @title, starts = @starts, length = @length, who = @who, video = @video, quiet = @quiet WHERE id = @id AND day_id = @day_id;

-- name: InterviewEventsKeep :exec
DELETE FROM interview_events WHERE day_id = @day_id AND id <> ALL(@keep::bigint[]);

-- name: InterviewEventMeeting :exec
UPDATE interview_events SET meeting_id = $2 WHERE id = $1;

-- name: InterviewPeople :many
SELECT * FROM interview_people WHERE day_id = $1 ORDER BY id;

-- name: InterviewPersonAdd :one
INSERT INTO interview_people (day_id, room_id, name, email) VALUES ($1, $2, $3, $4) RETURNING *;

-- A new address has not been written to yet.
-- name: InterviewPersonSave :execrows
UPDATE interview_people SET name = @name, out = @out,
    sent_at = CASE WHEN email = @email THEN sent_at END, undelivered = undelivered AND email = @email, email = @email
WHERE id = @id AND day_id = @day_id;

-- name: InterviewPersonDelete :execrows
DELETE FROM interview_people WHERE id = $1 AND day_id = $2;

-- name: InterviewPersonLink :exec
UPDATE interview_people SET link_no = $2, token_hash = $3, sent_at = CASE WHEN link_no = $2 THEN sent_at END WHERE id = $1;

-- name: InterviewPersonSent :exec
UPDATE interview_people SET sent_at = $2, undelivered = false WHERE id = $1;

-- name: InterviewPersonUndelivered :exec
UPDATE interview_people SET undelivered = true WHERE id = $1 AND link_no = $2 AND email = $3;

-- name: InterviewPerson :one
SELECT * FROM interview_people WHERE id = $1;

-- Somebody's link: they, the day and who organises it.
-- name: InterviewByLink :one
SELECT sqlc.embed(p), sqlc.embed(d), coalesce(nullif(u.display_name, ''), u.username)::text AS organiser, (u.disabled_at IS NOT NULL)::boolean AS closed
FROM interview_people p JOIN interview_days d ON d.id = p.day_id JOIN users u ON u.id = d.owner_id
WHERE p.token_hash = $1;

-- name: InterviewAparts :many
SELECT a.applicant_id, a.interviewer_id FROM interview_apart a JOIN interview_people p ON p.id = a.applicant_id WHERE p.day_id = $1;

-- name: InterviewApartClear :exec
DELETE FROM interview_apart WHERE applicant_id = $1;

-- Only interviewers of the same day.
-- name: InterviewApartAdd :exec
INSERT INTO interview_apart (applicant_id, interviewer_id)
SELECT a.id, i.id FROM interview_people a JOIN interview_people i ON i.day_id = a.day_id AND i.room_id IS NOT NULL
WHERE a.id = @applicant_id AND a.room_id IS NULL AND i.id = ANY(@interviewers::bigint[]);

-- name: InterviewPlaces :many
SELECT p.* FROM interview_places p JOIN interview_rooms r ON r.id = p.room_id WHERE r.day_id = $1 ORDER BY p.round, p.room_id;

-- name: InterviewPlaceSet :exec
INSERT INTO interview_places (room_id, round, applicant_id, fixed) VALUES ($1, $2, $3, $4)
ON CONFLICT (room_id, round) DO UPDATE SET applicant_id = excluded.applicant_id, fixed = excluded.fixed,
    -- Somebody else's interview begins with a call and a time of its own.
    meeting_id = CASE WHEN interview_places.applicant_id = excluded.applicant_id THEN interview_places.meeting_id END,
    finished_at = CASE WHEN interview_places.applicant_id = excluded.applicant_id THEN interview_places.finished_at END,
    extra = CASE WHEN interview_places.applicant_id = excluded.applicant_id THEN interview_places.extra ELSE 0 END;

-- Over an older one too: of a day moved to a later time since.
-- name: InterviewPlaceFinish :exec
UPDATE interview_places SET finished_at = $3 WHERE room_id = $1 AND round = $2;

-- name: InterviewPlaceExtra :exec
UPDATE interview_places SET extra = $3 WHERE room_id = $1 AND round = $2;

-- name: InterviewPersonHere :exec
UPDATE interview_people SET here_at = $2 WHERE id = $1;

-- name: InterviewPlaceRelease :exec
UPDATE interview_places SET fixed = false WHERE room_id = $1 AND round = $2;

-- name: InterviewPlaceDelete :exec
DELETE FROM interview_places WHERE room_id = $1 AND round = $2;

-- name: InterviewPlacesOut :exec
DELETE FROM interview_places WHERE applicant_id = $1;

-- name: InterviewPlaceMeeting :exec
UPDATE interview_places SET meeting_id = $3 WHERE room_id = $1 AND round = $2;

-- The calls of a day made so far.
-- name: InterviewMeetings :many
SELECT m.id, m.token FROM talk_meetings m WHERE m.ended_at IS NULL AND m.id IN (
    SELECT p.meeting_id FROM interview_places p JOIN interview_rooms r ON r.id = p.room_id WHERE r.day_id = @day_id
    UNION SELECT e.meeting_id FROM interview_events e WHERE e.day_id = @day_id);

-- A call still open; none: another is made.
-- name: InterviewMeetingOpen :one
SELECT token FROM talk_meetings WHERE id = $1 AND ended_at IS NULL AND (expires_at IS NULL OR expires_at > now());

-- The day decides who comes in and when, so the call has no lobby.
-- name: InterviewMeetingMark :one
UPDATE talk_meetings SET interview = true, open_door = true WHERE token = $1 RETURNING id;

-- Their page is open: noted twice a minute at most.
-- name: InterviewPersonSeen :exec
UPDATE interview_people SET seen_at = sqlc.arg(now)::timestamptz WHERE id = sqlc.arg(id) AND (seen_at IS NULL OR seen_at < sqlc.arg(now)::timestamptz - interval '30 seconds');

-- name: InterviewMessageAdd :exec
INSERT INTO interview_messages (person_id, from_person, text, at) VALUES ($1, $2, $3, $4);

-- What the organiser wrote to somebody since a time, the latest.
-- name: InterviewMessagesTo :many
SELECT id, text, at FROM interview_messages WHERE person_id = $1 AND NOT from_person AND at >= $2 ORDER BY id DESC LIMIT 5;

-- What the people of a day wrote to the organiser, the latest first.
-- name: InterviewMessagesFrom :many
SELECT m.id, m.person_id, p.name, m.text, m.at FROM interview_messages m JOIN interview_people p ON p.id = m.person_id
WHERE p.day_id = $1 AND m.from_person ORDER BY m.id DESC LIMIT 30;

-- Who is in the calls of a day now: each call's people, and the guests its
-- meeting knows by the hash of their secret.
-- name: InterviewCallsLive :many
SELECT m.id, m.token, coalesce((SELECT c.people FROM talk_calls c WHERE c.room_id = m.room_id AND c.ended_at IS NULL ORDER BY c.id DESC LIMIT 1), '{}')::bigint[] AS people
FROM talk_meetings m WHERE m.id = ANY(@ids::bigint[]) AND m.ended_at IS NULL AND m.room_id IS NOT NULL;

-- name: InterviewCallGuests :many
SELECT m.id AS meeting_id, g.id, g.token_hash FROM talk_guests g JOIN talk_meetings m ON m.room_id = g.room_id
WHERE m.id = ANY(@ids::bigint[]);

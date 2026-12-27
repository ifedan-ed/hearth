-- Interview seasons (internal/interviews season.go).

-- name: InterviewSeasonsOf :many
SELECT s.id, s.title, (SELECT count(*) FROM interview_applicants a WHERE a.season_id = s.id)::int AS applicants
FROM interview_seasons s WHERE s.owner_id = $1 ORDER BY s.id DESC;

-- name: InterviewSeasonAdd :one
INSERT INTO interview_seasons (owner_id, title) VALUES ($1, $2) RETURNING *;

-- name: InterviewSeason :one
SELECT * FROM interview_seasons WHERE id = $1 AND owner_id = $2;

-- Every change of a season's list or of who is on one of its days begins
-- here, before any day is held.
-- name: InterviewSeasonLock :one
SELECT * FROM interview_seasons WHERE id = $1 AND owner_id = $2 FOR UPDATE;

-- name: InterviewSeasonSave :exec
UPDATE interview_seasons SET title = @title WHERE id = @id;

-- name: InterviewSeasonDelete :exec
DELETE FROM interview_seasons WHERE id = $1;

-- name: InterviewSeasonDays :many
SELECT sqlc.embed(d),
    (SELECT count(*) FROM interview_people p WHERE p.day_id = d.id AND p.room_id IS NULL AND NOT p.out)::int AS applicants,
    (SELECT count(*) FROM interview_people p WHERE p.day_id = d.id AND p.room_id IS NOT NULL)::int AS interviewers
FROM interview_days d WHERE d.season_id = $1 ORDER BY d.held_on, d.starts, d.id;

-- name: InterviewDaySeason :exec
UPDATE interview_days SET season_id = $2 WHERE id = $1;

-- A day that leaves its season takes its people with it.
-- name: InterviewDayUnlist :exec
UPDATE interview_people SET applicant_id = NULL WHERE day_id = $1;

-- The list, each with the last day they are on (0: none).
-- name: InterviewListed :many
SELECT sqlc.embed(a), coalesce(p.id, 0)::bigint AS person_id, coalesce(p.day_id, 0)::bigint AS day_id
FROM interview_applicants a LEFT JOIN LATERAL (
    SELECT x.id, x.day_id FROM interview_people x JOIN interview_days d ON d.id = x.day_id
    WHERE x.applicant_id = a.id AND NOT x.out ORDER BY d.held_on DESC, x.id DESC LIMIT 1) p ON true
WHERE a.season_id = $1 ORDER BY lower(a.name), a.id;

-- name: InterviewListedAdd :one
INSERT INTO interview_applicants (season_id, name, email, declined) VALUES ($1, $2, $3, $4) RETURNING *;

-- name: InterviewListedSave :exec
UPDATE interview_applicants SET name = @name, email = @email, declined = @declined WHERE id = @id;

-- name: InterviewListedDelete :exec
DELETE FROM interview_applicants WHERE id = $1;

-- One name and address for somebody on the list and on its days.
-- name: InterviewPeopleNamed :exec
UPDATE interview_people p SET name = a.name,
    sent_at = CASE WHEN p.email = a.email THEN p.sent_at END, undelivered = p.undelivered AND p.email = a.email, email = a.email
FROM interview_applicants a WHERE a.id = $1 AND p.applicant_id = a.id;

-- Everything somebody on the list has on days. sheets: somebody began a
-- score sheet on them there.
-- name: InterviewPeopleOf :many
SELECT sqlc.embed(p), EXISTS (SELECT FROM interview_sheets s WHERE s.applicant_id = p.id)::boolean AS sheets
FROM interview_people p WHERE p.applicant_id = $1 ORDER BY p.out, p.id;

-- name: InterviewPersonList :exec
UPDATE interview_people SET applicant_id = $2 WHERE id = $1;

-- name: InterviewPersonOut :exec
UPDATE interview_people SET out = $2 WHERE id = $1;

-- Another day, with the same link and application; there they are new.
-- name: InterviewPersonMove :exec
UPDATE interview_people SET day_id = $2, out = false, sent_at = NULL, undelivered = false, here_at = NULL, seen_at = NULL, blind_no = NULL WHERE id = $1;

-- Whom somebody never meets, on another day: the same people, known by their
-- address, or by their name without one.
-- name: InterviewApartMove :exec
WITH had AS (DELETE FROM interview_apart x WHERE x.applicant_id = @person RETURNING x.interviewer_id)
INSERT INTO interview_apart (applicant_id, interviewer_id)
SELECT DISTINCT @person::bigint, n.id FROM had JOIN interview_people o ON o.id = had.interviewer_id
JOIN interview_people n ON n.day_id = @day AND n.room_id IS NOT NULL AND n.id <> o.id
    AND CASE WHEN o.email = '' THEN lower(n.name) = lower(o.name) ELSE lower(n.email) = lower(o.email) END;

-- The calls made for somebody's interviews.
-- name: InterviewMeetingsOf :many
SELECT m.token FROM talk_meetings m JOIN interview_places p ON p.meeting_id = m.id WHERE m.ended_at IS NULL AND p.applicant_id = $1;

-- name: InterviewFileUsed :one
SELECT EXISTS (SELECT FROM interview_people WHERE file_id = $1)::boolean;

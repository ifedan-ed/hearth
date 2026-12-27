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
UPDATE interview_seasons SET title = @title, notice = @notice WHERE id = @id;

-- name: InterviewSeasonDelete :exec
DELETE FROM interview_seasons WHERE id = $1;

-- first: when the day begins for an applicant. timed: there is a timetable, its
-- links were sent, or somebody came or left since.
-- name: InterviewSeasonDays :many
SELECT sqlc.embed(d),
    least(d.starts, (SELECT min(e.starts) FROM interview_events e WHERE e.day_id = d.id AND e.who <> 'interviewers'))::int AS first,
    (SELECT count(*) FROM interview_changes c WHERE c.day_id = d.id)::int AS changes,
    (EXISTS (SELECT FROM interview_places x JOIN interview_rooms r ON r.id = x.room_id WHERE r.day_id = d.id)
        OR EXISTS (SELECT FROM interview_people x WHERE x.day_id = d.id AND x.sent_at IS NOT NULL)
        OR EXISTS (SELECT FROM interview_changes c WHERE c.day_id = d.id))::boolean AS timed,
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

-- Whoever does not come waits for nothing.
-- name: InterviewListedSave :exec
UPDATE interview_applicants SET name = @name, undelivered = undelivered AND email = @email, email = @email, declined = @declined,
    wait_day = CASE WHEN NOT @declined THEN wait_day END WHERE id = @id;

-- name: InterviewListedLink :exec
UPDATE interview_applicants SET link_no = $2, token_hash = $3 WHERE id = $1;

-- name: InterviewListedInvited :exec
UPDATE interview_applicants SET invited_at = $2, undelivered = false WHERE id = $1;

-- name: InterviewListedUndelivered :exec
UPDATE interview_applicants SET undelivered = true WHERE id = $1 AND link_no = $2 AND email = $3;

-- name: InterviewListedRev :one
UPDATE interview_applicants SET rev = rev + 1 WHERE id = $1 RETURNING rev;

-- name: InterviewListedWait :exec
UPDATE interview_applicants SET wait_day = $2, wait_since = $3 WHERE id = $1;

-- name: InterviewWaitsEnd :exec
UPDATE interview_applicants SET wait_day = NULL WHERE wait_day = $1;

-- Somebody's link: they, the season and who organises it.
-- name: InterviewListedByLink :one
SELECT sqlc.embed(a), sqlc.embed(s), coalesce(nullif(u.display_name, ''), u.username)::text AS organiser, (u.disabled_at IS NOT NULL)::boolean AS closed
FROM interview_applicants a JOIN interview_seasons s ON s.id = a.season_id JOIN users u ON u.id = s.owner_id
WHERE a.token_hash = $1;

-- name: InterviewDayPlaces :exec
UPDATE interview_days SET open_places = $2 WHERE id = $1;

-- name: InterviewChangeAdd :exec
INSERT INTO interview_changes (day_id, name, came, at) VALUES ($1, $2, $3, $4);

-- name: InterviewChanges :many
SELECT * FROM interview_changes WHERE day_id = $1 ORDER BY id;

-- name: InterviewChangesClear :exec
DELETE FROM interview_changes WHERE day_id = $1;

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

-- The sheets on a season's applicants, those still to come among them: one for
-- each interviewer the timetable brings them together with, or who has begun
-- one. Of somebody no longer on a day, only what was sent.
-- name: InterviewSeasonSheets :many
SELECT p.applicant_id::bigint AS applicant, coalesce(s.marks, '{}')::jsonb AS marks, coalesce(s.done, false)::boolean AS done
FROM (SELECT x.applicant_id AS person, i.id AS interviewer FROM interview_places x JOIN interview_people i ON i.room_id = x.room_id WHERE x.applicant_id IS NOT NULL
    UNION SELECT y.applicant_id, y.interviewer_id FROM interview_sheets y) m
JOIN interview_people p ON p.id = m.person JOIN interview_applicants a ON a.id = p.applicant_id
LEFT JOIN interview_sheets s ON s.applicant_id = m.person AND s.interviewer_id = m.interviewer
WHERE a.season_id = $1 AND (NOT p.out OR s.done);

-- The organiser's order, from the first; whoever is not in it has no place.
-- name: InterviewRank :exec
UPDATE interview_applicants SET place = array_position(@applicants::bigint[], id) WHERE season_id = @season_id;

-- The same by the numbers people have while the names are hidden.
-- name: InterviewRankBlind :exec
UPDATE interview_applicants SET blind_place = array_position(@numbers::bigint[], blind_no::bigint) WHERE season_id = @season_id;

-- name: InterviewRankForget :exec
UPDATE interview_applicants SET blind_no = NULL, blind_place = NULL WHERE season_id = $1;

-- Whoever has no number gets one, at random, after those given.
-- name: InterviewRankNumbers :exec
UPDATE interview_applicants a SET blind_no = n.no
FROM (SELECT x.id, (row_number() OVER (ORDER BY random()) + (SELECT coalesce(max(y.blind_no), 0) FROM interview_applicants y WHERE y.season_id = @season_id))::int AS no
    FROM interview_applicants x WHERE x.season_id = @season_id AND x.blind_no IS NULL) n
WHERE a.id = n.id;

-- With the names shown, an order made without them is the order.
-- name: InterviewRankShown :exec
UPDATE interview_applicants a SET place = a.blind_place, blind_no = NULL, blind_place = NULL
WHERE a.season_id = $1 AND EXISTS (SELECT FROM interview_applicants b WHERE b.season_id = $1 AND b.blind_place IS NOT NULL);

-- name: InterviewSeasonShown :many
UPDATE interview_days SET blind = false WHERE season_id = $1 AND blind RETURNING id;

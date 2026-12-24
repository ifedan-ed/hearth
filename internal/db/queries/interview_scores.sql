-- Interview days' scores (internal/interviews/scores.go).

-- name: InterviewScoring :exec
UPDATE interview_days SET criteria = @criteria, blind = @blind, files_hidden = @files_hidden, scoring_closed = @scoring_closed WHERE id = @id;

-- name: InterviewFileFor :exec
UPDATE interview_people SET sees_file = id = ANY(@people::bigint[]) WHERE day_id = @day_id AND room_id IS NOT NULL;

-- Marks of criteria that are no longer there.
-- name: InterviewMarksForget :exec
UPDATE interview_sheets s SET marks = s.marks - @gone::text[] FROM interview_people p WHERE p.id = s.applicant_id AND p.day_id = @day_id;

-- Whoever has no number gets one, at random, after those given.
-- name: InterviewNumbers :exec
UPDATE interview_people p SET blind_no = n.no
FROM (SELECT x.id, (row_number() OVER (ORDER BY random()) + (SELECT coalesce(max(y.blind_no), 0) FROM interview_people y WHERE y.day_id = @day_id))::int AS no
    FROM interview_people x WHERE x.day_id = @day_id AND x.room_id IS NULL AND x.blind_no IS NULL) n
WHERE p.id = n.id;

-- name: InterviewNumbersForget :exec
UPDATE interview_people SET blind_no = NULL WHERE day_id = $1;

-- name: InterviewSheets :many
SELECT s.* FROM interview_sheets s JOIN interview_people p ON p.id = s.applicant_id WHERE p.day_id = $1 ORDER BY s.applicant_id, s.interviewer_id;

-- name: InterviewSheetSave :exec
INSERT INTO interview_sheets (applicant_id, interviewer_id, marks, notes, done) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (applicant_id, interviewer_id) DO UPDATE SET marks = excluded.marks, notes = excluded.notes, done = excluded.done;

-- name: InterviewPersonFile :exec
UPDATE interview_people SET file_id = $2 WHERE id = $1;

-- Forms (internal/forms): a form over one of its owner's tables, and the
-- answers that are that table's rows.

-- name: CreateForm :one
INSERT INTO forms (table_id, token, title, description, body)
VALUES ($1, $2, $3, $4, $5) RETURNING *;

-- A form with its table's owner and row count.
-- name: GetForm :one
SELECT sqlc.embed(f), COALESCE(t.owner_id, 0)::bigint AS owner_id, t.row_count
FROM forms f JOIN tbl_tables t ON t.id = f.table_id WHERE f.id = $1;

-- name: FormByToken :one
SELECT sqlc.embed(f), COALESCE(t.owner_id, 0)::bigint AS owner_id, t.row_count
FROM forms f JOIN tbl_tables t ON t.id = f.table_id WHERE f.token = $1;

-- The form's row, locked: a submission's transaction holds it while it
-- counts answers and looks for the person's own, so two answers at once
-- cannot both be the last one allowed or both be someone's first.
-- name: LockForm :one
SELECT * FROM forms WHERE id = $1 FOR UPDATE;

-- The forms over the tables one reaches (Tables' Mine gives the ids and
-- the levels), newest change first.
-- name: FormsOfTables :many
SELECT f.id, f.table_id, f.title, f.state, f.audience, f.opens_at, f.closes_at, f.modified_at, t.row_count
FROM forms f JOIN tbl_tables t ON t.id = f.table_id
WHERE f.table_id = ANY(sqlc.arg(tables)::bigint[])
ORDER BY f.modified_at DESC, f.id DESC;

-- The questions saved over the version read (0 rows: someone saved
-- meanwhile).
-- name: SaveFormBody :one
UPDATE forms SET title = $2, description = $3, body = $4, version = version + 1, modified_at = now()
WHERE id = $1 AND version = sqlc.arg(read)::integer RETURNING version;

-- name: SaveFormSettings :exec
UPDATE forms SET state = $2, audience = $3, opens_at = $4, closes_at = $5, max_answers = $6, one_each = $7,
       allow_edit = $8, notify_mail = $9, thanks = $10, modified_at = now()
WHERE id = $1;

-- name: SetFormAnswerScope :exec
UPDATE forms SET answer_scope_id = $2 WHERE id = $1;

-- name: SetFormFolder :exec
UPDATE forms SET folder_id = $2 WHERE id = $1;

-- name: DeleteForm :exec
DELETE FROM forms WHERE id = $1;

-- ---------------------------------------------------------------- answers --

-- name: CountFormAnswers :one
SELECT count(*)::bigint FROM form_answers WHERE form_id = $1;

-- A person's latest answer to a form, if any.
-- name: FormAnswerOf :one
SELECT a.row_id, r.version FROM form_answers a JOIN tbl_rows r ON r.id = a.row_id
WHERE a.form_id = $1 AND a.respondent_id = $2 ORDER BY a.row_id DESC LIMIT 1;

-- name: AddFormAnswer :exec
INSERT INTO form_answers (row_id, form_id, respondent_id) VALUES ($1, $2, $3);

-- name: TouchFormAnswer :exec
UPDATE form_answers SET edited_at = now() WHERE row_id = $1;

-- name: FormAnswer :one
SELECT * FROM form_answers WHERE row_id = $1;

-- ---------------------------------------------------------------- summary --
-- One statement per kind of figure, over every answer of the table
-- (forms summary.go), never one per question.

-- How often each value was given, per question key: a list's values
-- (several choices) each count once.
-- name: FormTallies :many
SELECT e.key::text AS key, v.value::text AS value, count(*)::bigint AS n
FROM tbl_rows r
CROSS JOIN LATERAL jsonb_each(r.data) AS e
CROSS JOIN LATERAL jsonb_array_elements_text(
    CASE WHEN jsonb_typeof(e.value) = 'array' THEN e.value ELSE jsonb_build_array(e.value) END) AS v (value)
WHERE r.table_id = sqlc.arg(table_id)::bigint AND e.key = ANY(sqlc.arg(keys)::text[])
GROUP BY e.key, v.value;

-- How many answered each question key, and the spread of its numbers
-- (numbers: how many were numbers; mean, least and most are 0 without).
-- name: FormFigures :many
SELECT e.key::text AS key, count(*)::bigint AS answered,
       count(*) FILTER (WHERE jsonb_typeof(e.value) = 'number')::bigint AS numbers,
       COALESCE(avg(CASE WHEN jsonb_typeof(e.value) = 'number' THEN (e.value)::numeric END), 0)::float8 AS mean,
       COALESCE(min(CASE WHEN jsonb_typeof(e.value) = 'number' THEN (e.value)::numeric END), 0)::float8 AS least,
       COALESCE(max(CASE WHEN jsonb_typeof(e.value) = 'number' THEN (e.value)::numeric END), 0)::float8 AS most
FROM tbl_rows r CROSS JOIN LATERAL jsonb_each(r.data) AS e
WHERE r.table_id = sqlc.arg(table_id)::bigint AND e.key = ANY(sqlc.arg(keys)::text[])
GROUP BY e.key;

-- The latest texts given to each question key, newest first, a few each
-- (tbl_rows (table_id, id) read backwards per key).
-- name: FormLatestTexts :many
SELECT k.key::text AS key, x.value::text AS value
FROM unnest(sqlc.arg(keys)::text[]) AS k (key)
CROSS JOIN LATERAL (
    SELECT r.data ->> k.key AS value FROM tbl_rows r
    WHERE r.table_id = sqlc.arg(table_id)::bigint AND r.data ? k.key
    ORDER BY r.id DESC LIMIT sqlc.arg(each)::integer
) AS x;

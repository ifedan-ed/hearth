-- Tables' import (internal/tables import.go): a file's staged rows and
-- the run that writes them into a table.

-- name: CreateTableImport :one
INSERT INTO tbl_imports (user_id, name, decimal_comma) VALUES ($1, $2, $3) RETURNING id;

-- name: StageTableImportRows :copyfrom
INSERT INTO tbl_import_rows (import_id, i, n, cells) VALUES ($1, $2, $3, $4);

-- name: StagedTableImport :exec
UPDATE tbl_imports SET state = 'staged', width = $2, total = $3, guesses = $4 WHERE id = $1;

-- name: DeleteTableImport :exec
DELETE FROM tbl_imports WHERE id = $1;

-- An import as its maker sees it (nobody else reaches one).
-- name: GetTableImport :one
SELECT * FROM tbl_imports WHERE id = $1 AND user_id = $2;

-- name: TableImportByID :one
SELECT * FROM tbl_imports WHERE id = $1;

-- A staged (or stopped) import given its plan and queued; nothing else
-- is run again.
-- name: QueueTableImport :one
UPDATE tbl_imports SET state = 'queued', plan = $3, done = 0, imported = 0, skipped = 0, error = '', finished_at = NULL
WHERE id = $1 AND user_id = $2 AND state IN ('staged', 'cancelled', 'failed')
RETURNING *;

-- The run starts (again, after a restart): its state, which says whether
-- it was cancelled meanwhile.
-- name: StartTableImport :one
UPDATE tbl_imports SET state = CASE WHEN state = 'cancelling' THEN state ELSE 'running' END, done = 0
WHERE id = $1 AND state IN ('queued', 'running', 'cancelling')
RETURNING state;

-- name: TableImportProgress :one
UPDATE tbl_imports SET done = $2 WHERE id = $1 RETURNING state;

-- name: FinishTableImport :exec
UPDATE tbl_imports SET state = 'done', done = total, imported = $2, skipped = $3, table_id = $4, finished_at = now()
WHERE id = $1;

-- name: EndTableImport :exec
UPDATE tbl_imports SET state = $2, error = $3, finished_at = now() WHERE id = $1;

-- A queued import is cancelled at once; a running one is asked to stop
-- (its run sees it between batches and undoes what it wrote).
-- name: CancelTableImport :one
UPDATE tbl_imports SET state = CASE WHEN state = 'queued' THEN 'cancelled' ELSE 'cancelling' END
WHERE id = $1 AND user_id = $2 AND state IN ('queued', 'running', 'cancelling')
RETURNING state;

-- The staged rows from i on, by key.
-- name: TableImportRows :many
SELECT i, n, cells FROM tbl_import_rows WHERE import_id = $1 AND i >= $2 ORDER BY i LIMIT $3;

-- name: ClearTableImportProblems :exec
UPDATE tbl_import_rows SET problem = NULL WHERE import_id = $1 AND problem IS NOT NULL;

-- name: MarkTableImportProblems :exec
UPDATE tbl_import_rows r SET problem = x.problem
FROM (SELECT unnest(sqlc.arg(places)::int[]) AS i, unnest(sqlc.arg(problems)::text[]) AS problem) x
WHERE r.import_id = sqlc.arg(import_id) AND r.i = x.i;

-- The rows left out, from i on, by key.
-- name: TableImportProblems :many
SELECT i, n, cells, problem::text AS problem FROM tbl_import_rows
WHERE import_id = $1 AND problem IS NOT NULL AND i >= $2 ORDER BY i LIMIT $3;

-- A column's values in the order first seen (a choice column's choices),
-- one more than wanted so too many can be told.
-- name: TableImportValues :many
SELECT v::text FROM (
    SELECT (cells)[sqlc.arg(col)::int] AS v, min(i) AS first FROM tbl_import_rows
    WHERE import_id = sqlc.arg(import_id) AND i >= sqlc.arg(from_row)::int GROUP BY 1
) d WHERE v IS NOT NULL AND v <> '' ORDER BY first LIMIT sqlc.arg(max_values)::int;

-- name: SweepTableImports :execrows
DELETE FROM tbl_imports WHERE created_at < now() - interval '1 day' AND state NOT IN ('queued', 'running', 'cancelling');
-- name: OwnTableTitleTaken :one
SELECT EXISTS (SELECT 1 FROM tbl_tables WHERE owner_id = $1 AND lower(title) = lower($2::text));

-- name: SetLocalGinPendingList :exec
SET LOCAL gin_pending_list_limit = '64MB';

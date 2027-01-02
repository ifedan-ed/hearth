-- Tables, the one rows engine (internal/tables): tables, their columns,
-- views, rows and the rows' versions. A table belongs to a space (a space's
-- list) or to an owner (a person's table). Windows of rows are built in Go
-- (internal/tables window.go), never here: their filters and order are
-- the view's.

-- ----------------------------------------------------------------- tables --

-- name: CreateTable :one
INSERT INTO tbl_tables (space_id, owner_id, scope_id, title, description, template, icon, item_read, item_edit,
                        allow_submit, content_approval, form)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING *;

-- name: GetTable :one
SELECT * FROM tbl_tables WHERE id = $1;

-- name: GetSpaceTable :one
SELECT * FROM tbl_tables WHERE id = $1 AND space_id = $2;

-- name: SpaceTables :many
SELECT * FROM tbl_tables WHERE space_id = $1 ORDER BY id;

-- A space's table with the space's address, for a link in an alert.
-- name: SpaceTableWithSlug :one
SELECT t.*, s.slug AS space_slug FROM tbl_tables t JOIN spaces s ON s.id = t.space_id WHERE t.id = $1;

-- name: UpdateTable :exec
UPDATE tbl_tables SET title = $2, description = $3, icon = $4, item_read = $5, item_edit = $6, allow_submit = $7,
       content_approval = $8, form = $9, modified_at = now()
WHERE id = $1;

-- A person's own tables' titles, in lower case: a home that makes a
-- table with something of its own (a form) numbers its title past them.
-- name: OwnTableTitles :many
SELECT lower(title)::text FROM tbl_tables WHERE owner_id = $1;

-- name: SetTableScope :exec
UPDATE tbl_tables SET scope_id = $2 WHERE id = $1;

-- name: DeleteTable :exec
DELETE FROM tbl_tables WHERE id = $1;

-- The two locks that keep a table's rows and its columns in step
-- (internal/tables, lock.go). A write of rows takes the table's row FOR
-- KEY SHARE before it reads the columns it checks values against: writes
-- of rows never wait on each other for it (nor on TouchTable's update),
-- but a change of columns, which takes the row FOR UPDATE, waits for
-- them, and they for it. So a value is never written under a column
-- deleted meanwhile, nor checked against choices taken away meanwhile.
-- name: LockTableForRows :one
SELECT id FROM tbl_tables WHERE id = $1 FOR KEY SHARE;

-- name: LockTableForColumns :one
SELECT id FROM tbl_tables WHERE id = $1 FOR UPDATE;

-- A write's mark on its table: the row count moves by delta and the table
-- is changed now, in the write's own transaction.
-- name: TouchTable :exec
UPDATE tbl_tables SET row_count = row_count + sqlc.arg(delta)::bigint, modified_at = now() WHERE id = $1;

-- The tables of no space a person reaches, with their level: one index
-- walk from each kind of grant (acl_grants_principal), newest change
-- first. Spaces' lists are Spaces' to list (their levels come from the space).
-- name: ReadableTables :many
WITH reach AS (
    SELECT g.scope_id, g.level FROM acl_grants g
    WHERE g.kind = 'user' AND g.principal_id = sqlc.arg(user_id)::bigint
    UNION ALL
    SELECT g.scope_id, g.level FROM acl_grants g
    WHERE g.kind = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint)
    UNION ALL
    SELECT g.scope_id, g.level FROM acl_grants g
    WHERE g.kind = 'team' AND g.principal_id IN (SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint)
    UNION ALL
    SELECT g.scope_id, g.level FROM acl_grants g
    WHERE g.kind = 'team_admins' AND g.principal_id IN (
        SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint AND role IN ('owner', 'admin'))
    UNION ALL
    SELECT g.scope_id, g.level FROM acl_grants g
    WHERE g.kind = 'everyone' AND g.principal_id = 0 AND NOT sqlc.arg(guest)::boolean
), best AS (
    SELECT scope_id, max(level)::smallint AS level FROM reach GROUP BY scope_id
)
SELECT t.*, b.level FROM best b JOIN tbl_tables t ON t.scope_id = b.scope_id
WHERE t.space_id IS NULL
ORDER BY t.modified_at DESC, t.id DESC LIMIT 500;

-- ---------------------------------------------------------------- columns --

-- name: CreateTableColumn :one
INSERT INTO tbl_columns (table_id, key, title, kind, required, settings, position)
VALUES ($1, $2, $3, $4, $5, $6, (SELECT COALESCE(max(position), 0) + 1 FROM tbl_columns c WHERE c.table_id = $1))
RETURNING *;

-- name: GetTableColumn :one
SELECT * FROM tbl_columns WHERE id = $1;

-- name: TableColumns :many
SELECT * FROM tbl_columns WHERE table_id = $1 ORDER BY position, id;

-- name: UpdateTableColumn :exec
UPDATE tbl_columns SET title = $2, required = $3, settings = $4, position = $5 WHERE id = $1;

-- Whether any row holds a value under a column's key (its data or a
-- change waiting for approval): an empty column may change its kind in
-- place (KeepColumns).
-- name: TableColumnHasValues :one
SELECT EXISTS (SELECT 1 FROM tbl_rows WHERE table_id = sqlc.arg(table_id)::bigint
    AND (data ? sqlc.arg(key)::text OR coalesce(approved_values ? sqlc.arg(key)::text, false)))::bool;

-- name: SetTableColumnKind :exec
UPDATE tbl_columns SET kind = $2 WHERE id = $1;

-- name: DeleteTableColumn :exec
DELETE FROM tbl_columns WHERE id = $1;

-- name: TableColumnKeyTaken :one
SELECT EXISTS (SELECT 1 FROM tbl_columns WHERE table_id = $1 AND key = sqlc.arg(key)::text);

-- A deleted column's values leave every row.
-- name: DropRowValue :exec
UPDATE tbl_rows SET data = data - sqlc.arg(key)::text, approved_values = approved_values - sqlc.arg(key)::text
WHERE table_id = $1 AND (data ? sqlc.arg(key)::text OR approved_values ? sqlc.arg(key)::text);

-- ------------------------------------------------------------------ views --

-- name: CreateTableView :one
INSERT INTO tbl_views (table_id, owner_id, kind, title, columns, filters, sort, group_by, settings, is_default, position)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, (SELECT COALESCE(max(position), 0) + 1 FROM tbl_views v WHERE v.table_id = $1))
RETURNING *;

-- name: GetTableView :one
SELECT * FROM tbl_views WHERE id = $1;

-- A table's views as one person sees them: everyone's and their own.
-- name: TableViews :many
SELECT * FROM tbl_views WHERE table_id = $1 AND (owner_id IS NULL OR owner_id = sqlc.arg(viewer)::bigint)
ORDER BY owner_id NULLS FIRST, position, id;

-- Every view of a table, whoever's (a deleted column leaves them all).
-- name: AllTableViews :many
SELECT * FROM tbl_views WHERE table_id = $1 ORDER BY id;

-- name: UpdateTableView :exec
UPDATE tbl_views SET kind = $2, title = $3, columns = $4, filters = $5, sort = $6, group_by = $7, settings = $8,
       is_default = $9
WHERE id = $1;

-- name: ClearDefaultTableView :exec
UPDATE tbl_views SET is_default = false WHERE table_id = $1 AND id <> $2 AND owner_id IS NULL;

-- name: DeleteTableView :exec
DELETE FROM tbl_views WHERE id = $1;

-- A new column shows in the default view, as SharePoint's "Add to default
-- view": after the made columns and before the built-in ones (Modified),
-- so the made columns stay side by side for a paste from a spreadsheet.
-- name: AddColumnToDefaultTableView :exec
UPDATE tbl_views SET columns =
    ARRAY(SELECT c FROM unnest(columns) WITH ORDINALITY u (c, o) WHERE NOT (c = ANY(sqlc.arg(builtins)::text[])) ORDER BY o)
    || sqlc.arg(key)::text
    || ARRAY(SELECT c FROM unnest(columns) WITH ORDINALITY u (c, o) WHERE c = ANY(sqlc.arg(builtins)::text[]) ORDER BY o)
WHERE table_id = $1 AND is_default AND NOT (sqlc.arg(key)::text = ANY(columns));

-- ------------------------------------------------------------------- rows --

-- name: GetRow :one
SELECT * FROM tbl_rows WHERE id = $1 AND table_id = $2;

-- A row to change or delete, locked until the write's transaction ends,
-- so two changes of one row over the same version never both pass.
-- name: GetRowForUpdate :one
SELECT * FROM tbl_rows WHERE id = $1 AND table_id = $2 FOR UPDATE;

-- name: UpdateRow :one
UPDATE tbl_rows SET data = $3, version = version + 1, approval = $4, approved_values = $5,
       modified_by = $6, modified_at = now()
WHERE id = $1 AND table_id = $2 RETURNING *;

-- A decision on a row's waiting values. Rejected, readers keep the ones
-- last approved.
-- name: SetRowApproval :exec
UPDATE tbl_rows SET approval = $3, approved_values = CASE WHEN $3 = 'approved' THEN NULL ELSE approved_values END
WHERE id = $1 AND table_id = $2;

-- Content approval switched on or off: what people see now stays what
-- they see, and nothing waits for a decision (as for a library).
-- name: ForgetRowApprovals :exec
UPDATE tbl_rows SET approval = NULL, approved_values = NULL WHERE table_id = $1 AND approval <> 'approved';

-- name: CancelRowApprovals :exec
UPDATE space_approvals SET status = 'cancelled', decided_at = now()
WHERE target = 'item' AND purpose = 'content' AND status = 'pending' AND container_id = $1;

-- Which of these rows an owner is asked to approve now: a waiting one
-- that is not among them had its request withdrawn.
-- name: RowsAsked :many
SELECT target_id FROM space_approvals
WHERE target = 'item' AND purpose = 'content' AND status = 'pending'
  AND container_id = sqlc.arg(table_id)::bigint AND target_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: SetRowScope :exec
UPDATE tbl_rows SET scope_id = $3 WHERE id = $1 AND table_id = $2;

-- name: DeleteRow :exec
DELETE FROM tbl_rows WHERE id = $1 AND table_id = $2;

-- name: AddRowVersion :exec
INSERT INTO tbl_row_versions (row_id, version, data, modified_by, modified_at) VALUES ($1, $2, $3, $4, $5);

-- name: RowVersions :many
SELECT v.version, v.data, v.modified_at, COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS modified_name
FROM tbl_row_versions v LEFT JOIN users u ON u.id = v.modified_by
WHERE v.row_id = $1 ORDER BY v.version DESC;

-- The values of one column of some rows of a table: a lookup column's
-- titles. They are shown to everyone who reads the other table, so a
-- change that waits for approval is not in them.
-- name: RowTitles :many
SELECT r.id, COALESCE(CASE WHEN t.content_approval AND r.approval <> 'approved' AND r.approved_values IS NOT NULL
                          THEN r.approved_values ELSE r.data END ->> sqlc.arg(key)::text, '')::text AS title
FROM tbl_rows r JOIN tbl_tables t ON t.id = r.table_id
WHERE r.table_id = sqlc.arg(table_id)::bigint AND r.id = ANY(sqlc.arg(ids)::bigint[]);

-- name: TableHasRowInScopes :one
SELECT EXISTS (SELECT 1 FROM tbl_rows WHERE table_id = $1 AND scope_id = ANY(sqlc.arg(scopes)::bigint[]));

-- Several rows at once (a paste, an import's batch), in the order given.
-- name: CreateRows :many
INSERT INTO tbl_rows (table_id, data, approval, created_by, modified_by)
SELECT sqlc.arg(table_id)::bigint, d.data, sqlc.narg(approval)::text, sqlc.narg(created_by)::bigint, sqlc.narg(created_by)::bigint
FROM unnest(sqlc.arg(data)::jsonb[]) WITH ORDINALITY AS d (data, n)
ORDER BY d.n
RETURNING *;

-- A person's own tables, with their scopes' ids: deleted before the
-- person (ForgetUser). Left to the account's cascade, the table's delete
-- and its rows' "made by" being set to NULL run in one statement, and
-- the second checks a row's table the first has just removed.
-- name: OwnedTables :many
SELECT id, scope_id FROM tbl_tables WHERE owner_id = $1;

-- ---------------------------------------------------- the content index --

-- One row with its table and, for a space's list, its space: what the
-- content index reads to store a row (internal/tables index.go). cols_sig
-- changes when a column of the table is added, renamed, moved or removed
-- (a row's text names its columns; a calculated column's formula is in its settings); IndexStaleRows computes the same.
-- name: IndexRow :one
SELECT sqlc.embed(r), sqlc.embed(t), COALESCE(s.slug, '')::text AS space_slug, COALESCE(s.title, '')::text AS space_title,
       COALESCE((SELECT md5(string_agg(c.key || '=' || c.title || '=' || c.settings::text, ',' ORDER BY c.position, c.id))
                 FROM tbl_columns c WHERE c.table_id = r.table_id), '')::text AS cols_sig
FROM tbl_rows r JOIN tbl_tables t ON t.id = r.table_id LEFT JOIN spaces s ON s.id = t.space_id
WHERE r.id = $1;

-- Rows by id with their space's address and name (empty for a person's
-- table): the hits of a search, before each is judged for the person.
-- name: RowsByID :many
SELECT sqlc.embed(r), COALESCE(s.slug, '')::text AS space_slug, COALESCE(s.title, '')::text AS space_title
FROM tbl_rows r JOIN tbl_tables t ON t.id = r.table_id LEFT JOIN spaces s ON s.id = t.space_id
WHERE r.id = ANY(sqlc.arg(ids)::bigint[]);

-- The tables of no space a person reaches, by id (ReadableTables' rule):
-- where their search may look.
-- name: ReadableTableIDs :many
SELECT t.id FROM tbl_tables t
WHERE t.space_id IS NULL AND t.scope_id IN (
    SELECT g.scope_id FROM acl_grants g
    WHERE g.kind = 'user' AND g.principal_id = sqlc.arg(user_id)::bigint
    UNION ALL
    SELECT g.scope_id FROM acl_grants g
    WHERE g.kind = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint)
    UNION ALL
    SELECT g.scope_id FROM acl_grants g
    WHERE g.kind = 'team' AND g.principal_id IN (SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint)
    UNION ALL
    SELECT g.scope_id FROM acl_grants g
    WHERE g.kind = 'team_admins' AND g.principal_id IN (
        SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint AND role IN ('owner', 'admin'))
    UNION ALL
    SELECT g.scope_id FROM acl_grants g
    WHERE g.kind = 'everyone' AND g.principal_id = 0 AND NOT sqlc.arg(guest)::boolean);

-- Rows added with nothing read back (an import into a table whose home
-- hears of no writes): the same INSERT as CreateRows, without the rows'
-- values and search text coming back.
-- name: CreateRowsQuiet :execrows
INSERT INTO tbl_rows (table_id, data, approval, created_by, modified_by)
SELECT sqlc.arg(table_id)::bigint, d.data, sqlc.narg(approval)::text, sqlc.narg(created_by)::bigint, sqlc.narg(created_by)::bigint
FROM unnest(sqlc.arg(data)::jsonb[]) WITH ORDINALITY AS d (data, n)
ORDER BY d.n;

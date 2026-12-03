-- Home's Customize choice (internal/httpapi/home.go): the order the
-- person put sections in (the widgets column) and the ones they hid.
-- name: GetDashboardLayout :one
SELECT widgets, hidden FROM dashboard_layouts WHERE user_id = $1;

-- name: PutDashboardLayout :exec
INSERT INTO dashboard_layouts (user_id, widgets, hidden) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET widgets = excluded.widgets, hidden = excluded.hidden, updated_at = now();

-- Home's first steps: whether the person shares anything and has a
-- mailbox connected, in one look (two index probes); and, in the same
-- look, the entry of their upload folder (NULL: the top of their files),
-- which Home's Upload shows (a third probe, by the table's key).
-- name: HomeStarted :one
SELECT EXISTS (SELECT 1 FROM shares WHERE owner_id = sqlc.arg(user_id)::bigint) AS shares,
       EXISTS (SELECT 1 FROM mail_accounts WHERE user_id = sqlc.arg(user_id)::bigint) AS mail,
       (SELECT folder_id FROM user_upload_folder WHERE user_id = sqlc.arg(user_id)::bigint) AS upload_folder;

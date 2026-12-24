-- name: GetOfficeSettings :one
SELECT * FROM office_settings WHERE id;

-- The one row, with the defaults the table declares, when it is missing
-- (a database emptied by tests).
-- name: EnsureOfficeSettings :exec
INSERT INTO office_settings DEFAULT VALUES ON CONFLICT (id) DO NOTHING;

-- name: SetOfficeSettings :one
UPDATE office_settings SET
    enabled = $1, hearth_office_url = $2, hearth_office_internal_url = $3,
    wopi_url = $4, wopi_allow = $5,
    group_ids = $6, extensions = $7, default_format = $8,
    watermark_enabled = $9, watermark_text = $10, watermark_all = $11, watermark_read_only = $12,
    watermark_shares = $13, watermark_links = $14, watermark_hide_download = $15,
    watermark_group_ids = $16, watermark_tag_ids = $17, prime_editor = $18, updated_at = now()
WHERE id RETURNING *;

-- Office's switch alone (Administration, Apps).
-- name: SetOfficeEnabled :exec
UPDATE office_settings SET enabled = $1, updated_at = now() WHERE id;

-- name: GetUserOffice :one
SELECT * FROM user_office WHERE user_id = $1;

-- name: PutUserOffice :exec
INSERT INTO user_office (user_id, interface, theme, zotero_key, sign_cert, sign_ca, sign_key)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (user_id) DO UPDATE SET interface = excluded.interface, theme = excluded.theme,
    zotero_key = excluded.zotero_key, sign_cert = excluded.sign_cert, sign_ca = excluded.sign_ca,
    sign_key = excluded.sign_key, updated_at = now();

-- name: ListOfficeTemplates :many
SELECT * FROM office_templates ORDER BY kind, lower(name);

-- name: GetOfficeTemplate :one
SELECT * FROM office_templates WHERE id = $1;

-- name: AddOfficeTemplate :one
INSERT INTO office_templates (kind, name, ext, size) VALUES ($1, $2, $3, $4) RETURNING *;

-- name: DeleteOfficeTemplate :exec
DELETE FROM office_templates WHERE id = $1;

-- name: ListOfficeFonts :many
SELECT * FROM office_fonts ORDER BY lower(name);

-- name: GetOfficeFont :one
SELECT * FROM office_fonts WHERE id = $1;

-- name: AddOfficeFont :one
INSERT INTO office_fonts (name, size) VALUES ($1, $2) RETURNING *;

-- name: DeleteOfficeFont :exec
DELETE FROM office_fonts WHERE id = $1;

-- Tag ids a file carries (secure view by tag).
-- name: TagIDsOfFile :many
SELECT tag_id FROM file_tags WHERE file_id = $1;

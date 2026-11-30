-- name: GetTheming :one
SELECT * FROM theming WHERE id;

-- name: UpdateTheming :one
UPDATE theming SET name = $1, slogan = $2, primary_color = $3, background_kind = $4, background_color = $5,
    imprint_url = $6, privacy_url = $7, user_theming = $8, app_order = $9, app_hidden = $10, home_layout = $11, signin_design = $12, updated_at = now()
WHERE id
RETURNING *;

-- Image etags only: what the page needs to link the images.
-- name: ListThemingImageTags :many
SELECT kind, etag FROM theming_images ORDER BY kind;

-- name: GetThemingImage :one
SELECT * FROM theming_images WHERE kind = $1;

-- name: PutThemingImage :exec
INSERT INTO theming_images (kind, mime, data, etag) VALUES ($1, $2, $3, $4)
ON CONFLICT (kind) DO UPDATE SET mime = excluded.mime, data = excluded.data, etag = excluded.etag, updated_at = now();

-- name: DeleteThemingImage :exec
DELETE FROM theming_images WHERE kind = $1;

-- name: GetUserTheming :one
SELECT user_id, theme, dyslexia_font, primary_color, app_custom, app_order, app_hidden, home_layout, updated_at
FROM user_theming WHERE user_id = $1;

-- name: PutUserTheming :exec
INSERT INTO user_theming (user_id, theme, dyslexia_font, primary_color, app_custom, app_order, app_hidden, home_layout)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (user_id) DO UPDATE SET theme = excluded.theme, dyslexia_font = excluded.dyslexia_font,
    primary_color = excluded.primary_color, app_custom = excluded.app_custom, app_order = excluded.app_order,
    app_hidden = excluded.app_hidden, home_layout = excluded.home_layout, updated_at = now();

-- The one row, with the defaults the table declares, when it is missing
-- (a database emptied by tests or a restore of selected tables).
-- name: EnsureTheming :exec
INSERT INTO theming DEFAULT VALUES ON CONFLICT (id) DO NOTHING;

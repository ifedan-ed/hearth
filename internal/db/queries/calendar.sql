-- The web calendar (internal/httpapi/events.go).

-- name: SearchAttendees :many
-- People with an address to invite, by name or address (not guests, not
-- disabled accounts), as Nextcloud's calendar suggests them.
SELECT id, username, display_name, email::text AS email FROM users
WHERE disabled_at IS NULL AND kind = 'user' AND email IS NOT NULL
  AND (lower(username) LIKE lower(sqlc.arg(q)::text) || '%'
       OR lower(display_name) LIKE '%' || lower(sqlc.arg(q)::text) || '%'
       OR lower(email) LIKE lower(sqlc.arg(q)::text) || '%')
ORDER BY lower(display_name), lower(username)
LIMIT sqlc.arg(lim);

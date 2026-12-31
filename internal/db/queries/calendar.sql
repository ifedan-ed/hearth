-- The web calendar (internal/httpapi/events.go).

-- name: SearchAttendees :many
-- People with an address to invite, by name or address (not guests, not
-- disabled accounts), for the invite field's suggestions.
SELECT id, username, display_name, email::text AS email FROM users
WHERE disabled_at IS NULL AND kind = 'user' AND email IS NOT NULL
  AND (starts_with(lower(username), lower(sqlc.arg(q)::text))
       OR strpos(lower(display_name), lower(sqlc.arg(q)::text)) > 0
       OR starts_with(lower(email), lower(sqlc.arg(q)::text)))
ORDER BY lower(display_name), lower(username)
LIMIT sqlc.arg(lim);

-- ConferenceList after conference_connections.sql.
\set u random(1, 200)
SELECT c.id, c.provider, c.email, c.registration, c.status, c.updated_at
FROM conference_connections c JOIN users u ON u.id = c.user_id
WHERE c.user_id = :u::bigint AND u.kind = 'user' AND u.disabled_at IS NULL
ORDER BY c.provider;

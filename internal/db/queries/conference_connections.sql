-- An existing connection uses its credential generation. Only when
-- absent do we need the version retained across disconnects. Neither
-- the sign-in check nor the settings screen reads credentials.
-- name: ConferenceTarget :one
SELECT coalesce(c.id, '')::text AS id,
       coalesce(c.generation, (SELECT v.generation FROM conference_connection_versions v
                               WHERE v.user_id = u.id AND v.provider = @provider::text), 0)::bigint AS generation,
       coalesce(c.registration, '')::text AS registration, coalesce(c.status, '')::text AS status,
       coalesce(c.host_id, '')::text AS host_id, coalesce(c.org_id, '')::text AS org_id,
       coalesce(c.status = 'refreshing' AND c.updated_at > now() - interval '1 minute', false)::boolean AS busy
FROM users u
LEFT JOIN conference_connections c ON c.user_id = u.id AND c.provider = @provider::text
WHERE u.id = @user_id AND u.kind = 'user' AND u.disabled_at IS NULL;

-- name: ConferenceList :many
SELECT c.id, c.provider, c.email, c.registration, c.status, c.updated_at
FROM conference_connections c JOIN users u ON u.id = c.user_id
WHERE c.user_id = @user_id AND u.kind = 'user' AND u.disabled_at IS NULL
ORDER BY c.provider;

-- name: ConferenceForMeeting :one
SELECT c.* FROM conference_connections c JOIN users u ON u.id = c.user_id
WHERE c.id = @id AND c.user_id = @user_id AND c.provider = @provider
  AND c.registration = @registration AND u.kind = 'user' AND u.disabled_at IS NULL;

-- Claim the version observed before consent in the same statement as
-- the insert. Concurrent initial callbacks can see the same empty slot
-- even when one has already connected and disconnected during exchange.
-- name: ConferenceAttach :execrows
WITH claimed AS (
    INSERT INTO conference_connection_versions (user_id, provider)
    SELECT u.id, @provider::text FROM users u
    WHERE u.id = @user_id AND u.kind = 'user' AND u.disabled_at IS NULL
    ON CONFLICT (user_id, provider) DO UPDATE
        SET generation = conference_connection_versions.generation + 1
        WHERE conference_connection_versions.generation = @generation::bigint
    RETURNING user_id
)
INSERT INTO conference_connections
    (id, user_id, provider, registration, host_id, org_id, email, status, access_sealed, refresh_sealed, expires_at)
SELECT @id::text, claimed.user_id, @provider::text, @registration::text, @host_id::text, @org_id::text, @email::text,
       'ready', @access_sealed::bytea, @refresh_sealed::bytea, @expires_at::timestamptz
FROM claimed
ON CONFLICT (user_id, provider) DO NOTHING;

-- Advance exactly one generation. A fresh consent arrives verified. A
-- rotated pair is stored as 'checking' before any further network request.
-- name: ConferenceReplace :execrows
UPDATE conference_connections c
SET generation = c.generation + 1, status = @next_status::text, email = @email,
    access_sealed = @access_sealed::bytea, refresh_sealed = @refresh_sealed::bytea,
    expires_at = @expires_at, updated_at = now()
FROM users u
WHERE c.user_id = u.id AND u.kind = 'user' AND u.disabled_at IS NULL
  AND c.id = @id AND c.user_id = @user_id AND c.provider = @provider AND c.registration = @registration
  AND c.org_id = @org_id AND c.host_id = @host_id
  AND c.generation = @generation AND c.status = @prior_status::text;

-- Claim before contacting the provider. A refresh with unknown outcome
-- cannot simply run again after a lease expires. A new consent can replace
-- an abandoned claim. A stale completion loses the generation check.
-- name: ConferenceTransition :execrows
UPDATE conference_connections c
SET status = @next_status::text, updated_at = now(),
    access_sealed = CASE WHEN @next_status::text = 'reconnect' THEN NULL ELSE c.access_sealed END,
    refresh_sealed = CASE WHEN @next_status::text = 'reconnect' THEN NULL ELSE c.refresh_sealed END
FROM users u
WHERE c.user_id = u.id AND u.kind = 'user' AND u.disabled_at IS NULL
  AND c.id = @id AND c.user_id = @user_id AND c.provider = @provider AND c.registration = @registration
  AND c.generation = @generation AND c.status = @prior_status::text;

-- Allow the user to remove a connection even when its registration was
-- disabled. A stale settings screen must not detach a replacement.
-- name: ConferenceDisconnect :execrows
DELETE FROM conference_connections
WHERE id = @id AND user_id = @user_id AND provider = @provider;

-- Administration, Meetings: how many active members have a meeting
-- account connected, per provider and app registration. A count only:
-- no account, address or credential leaves the statement.
-- name: ConferenceCounts :many
SELECT c.provider, c.registration, count(*)::bigint AS people
FROM conference_connections c JOIN users u ON u.id = c.user_id
WHERE u.kind = 'user' AND u.disabled_at IS NULL
GROUP BY c.provider, c.registration;

-- name: UpsertPushDevice :one
-- A token moves to whoever registers it last, once push.Register has
-- seen that its owner's session is gone or that it is the same phone (a
-- phone signed into another account must not keep getting the first one's
-- notifications, and nobody else takes a live session's phone over).
INSERT INTO push_devices (user_id, session_id, platform, token, apns_environment, kind, talk_servers, phone_key)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (token) DO UPDATE SET user_id = EXCLUDED.user_id, session_id = EXCLUDED.session_id,
    platform = EXCLUDED.platform, apns_environment = EXCLUDED.apns_environment, kind = EXCLUDED.kind, talk_servers = EXCLUDED.talk_servers,
    phone_key = EXCLUDED.phone_key, last_used_at = now()
RETURNING *;

-- name: PushDeviceByToken :many
-- Whose a token is now (at most one row: token is unique).
SELECT * FROM push_devices WHERE token = $1;

-- name: DeletePushDevice :execrows
DELETE FROM push_devices WHERE user_id = $1 AND token = $2;

-- name: DeletePushDeviceByToken :exec
DELETE FROM push_devices WHERE token = $1;

-- name: DeletePushDevicesOfSession :exec
DELETE FROM push_devices WHERE session_id = $1;

-- name: ListPushDevices :many
-- A person's phones of one kind: alert tokens for notifications, voip
-- tokens for calls.
SELECT * FROM push_devices WHERE user_id = $1 AND kind = $2 ORDER BY id;

-- name: TouchPushDevice :exec
UPDATE push_devices SET last_used_at = now() WHERE id = $1;

-- name: UpsertWebPushSubscription :exec
-- A browser's subscription, bound to the session that sent it last (the
-- same browser signed in again sends it again under its new session).
INSERT INTO web_push_subscriptions (user_id, session_id, endpoint, p256dh, auth)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (endpoint) DO UPDATE SET user_id = EXCLUDED.user_id, session_id = EXCLUDED.session_id,
    p256dh = EXCLUDED.p256dh, auth = EXCLUDED.auth, last_used_at = now();

-- name: WebPushSubscriptionByEndpoint :many
-- Whose a subscription is now (at most one row: endpoint is unique).
SELECT * FROM web_push_subscriptions WHERE endpoint = $1;

-- name: DeleteWebPushSubscription :execrows
DELETE FROM web_push_subscriptions WHERE user_id = $1 AND endpoint = $2;

-- name: DeleteWebPushSubscriptionByEndpoint :exec
DELETE FROM web_push_subscriptions WHERE endpoint = $1;

-- name: DeleteWebPushSubscriptionsOfSession :exec
DELETE FROM web_push_subscriptions WHERE session_id = $1;

-- name: ListWebPushSubscriptions :many
SELECT * FROM web_push_subscriptions WHERE user_id = $1 ORDER BY id;

-- name: TouchWebPushSubscription :exec
UPDATE web_push_subscriptions SET last_used_at = now() WHERE id = $1;

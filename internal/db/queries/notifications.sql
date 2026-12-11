-- name: CreateNotification :one
INSERT INTO notifications (user_id, kind, subject, link) VALUES ($1, $2, $3, $4) RETURNING *;

-- name: ListNotifications :many
SELECT * FROM notifications WHERE user_id = $1 ORDER BY id DESC LIMIT $2;

-- name: CountUnreadNotifications :one
SELECT count(*) FROM notifications WHERE user_id = $1 AND read_at IS NULL;

-- name: MarkNotificationRead :execrows
UPDATE notifications SET read_at = now() WHERE id = $1 AND user_id = $2 AND read_at IS NULL;

-- name: MarkAllNotificationsRead :execrows
UPDATE notifications SET read_at = now() WHERE user_id = $1 AND read_at IS NULL;

-- name: DeleteNotification :execrows
DELETE FROM notifications WHERE id = $1 AND user_id = $2;

-- Clear all: every notification of a person up to the newest one the
-- asker had listed (through; 0: every one), so one that arrived since is
-- not deleted unseen.
-- name: DeleteNotificationsThrough :execrows
DELETE FROM notifications WHERE user_id = $1 AND (sqlc.arg(through)::bigint = 0 OR id <= sqlc.arg(through)::bigint);

-- What a person is told by mail (notification_prefs; no row: the
-- defaults).
-- name: GetNotificationPrefs :one
SELECT COALESCE((SELECT mail_mentions FROM notification_prefs WHERE user_id = $1), true)::boolean AS mail_mentions;

-- name: SetNotificationPrefs :exec
INSERT INTO notification_prefs (user_id, mail_mentions) VALUES ($1, $2)
ON CONFLICT (user_id) DO UPDATE SET mail_mentions = EXCLUDED.mail_mentions;

-- The address a mention is mailed to: none when the person switched it
-- off, has no address, or is disabled.
-- name: MentionMailAddress :one
SELECT u.email::text FROM users u LEFT JOIN notification_prefs p ON p.user_id = u.id
WHERE u.id = $1 AND u.disabled_at IS NULL AND COALESCE(p.mail_mentions, true) AND COALESCE(u.email, '') <> '';

-- A person's address for a notification their module mails by its own
-- setting (a form's "Email me each answer"): an account that is on and
-- has one.
-- name: NotificationMailAddress :one
SELECT u.email::text FROM users u WHERE u.id = $1 AND u.disabled_at IS NULL AND COALESCE(u.email, '') <> '';

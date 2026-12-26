-- name: CreateNotification :one
INSERT INTO notifications (user_id, kind, subject, link) VALUES ($1, $2, $3, $4) RETURNING *;

-- Whether a person has been told this of the thing the link ends in (an
-- event's address keeps its end when the event moves to another day).
-- name: NotificationGiven :one
SELECT EXISTS (SELECT 1 FROM notifications
    WHERE user_id = @user_id AND subject = @subject AND right(link, length(@link_end::text)) = @link_end::text);

-- The newest, leaving out some kinds (Talk's, in the Hearth phone apps of
-- a person with Talk: push.Service.TalkOn). An empty list leaves out none;
-- never NULL.
-- name: ListNotifications :many
SELECT * FROM notifications WHERE user_id = @user_id AND (@before_id::bigint = 0 OR id < @before_id::bigint)
    AND kind <> ALL (@without::text[]) ORDER BY id DESC LIMIT @lim;

-- name: CountUnreadNotifications :one
SELECT count(*) FROM notifications WHERE user_id = @user_id AND read_at IS NULL AND kind <> ALL (@without::text[]);

-- name: MarkNotificationRead :execrows
UPDATE notifications SET read_at = now() WHERE id = $1 AND user_id = $2 AND read_at IS NULL;

-- name: MarkAllNotificationsRead :many
UPDATE notifications SET read_at = now() WHERE user_id = @user_id AND read_at IS NULL AND kind <> ALL (@without::text[]) RETURNING id;

-- A person's unread notifications of one kind that open one place and
-- whose subject begins in one of these ways (a ringing call's, answered).
-- name: MarkNotificationsReadAt :many
UPDATE notifications SET read_at = now()
WHERE user_id = @user_id AND kind = @kind AND link = @link AND read_at IS NULL
  AND subject LIKE ANY (@subjects::text[])
RETURNING id;

-- People's notifications of one kind that open one place or something in
-- it (its address with a query), when the place is gone for them.
-- name: DeleteNotificationsAt :many
DELETE FROM notifications WHERE user_id = ANY(@users::bigint[]) AND kind = @kind
  AND (link = @link::text OR starts_with(link, @link::text || '?')) RETURNING id, user_id;

-- name: DeleteNotification :execrows
DELETE FROM notifications WHERE id = $1 AND user_id = $2;

-- Clear all: every notification of a person up to the newest one the
-- asker had listed (through; 0: every one), so one that arrived since is
-- not deleted unseen.
-- name: DeleteNotificationsThrough :many
DELETE FROM notifications WHERE user_id = @user_id AND (@through::bigint = 0 OR id <= @through::bigint)
  AND kind <> ALL (@without::text[]) RETURNING id;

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

-- Mailboxes Hearth makes on Hearth Mail for new members (internal/mailprov).

-- name: MailProvisioning :many
-- No row: never set up.
SELECT * FROM mail_provisioning;

-- name: SaveMailProvisioning :one
INSERT INTO mail_provisioning (id, enabled, domain, pattern, quota_mb, retention_days, updated_at)
VALUES (true, $1, $2, $3, $4, $5, now())
ON CONFLICT (id) DO UPDATE SET enabled = excluded.enabled, domain = excluded.domain, pattern = excluded.pattern,
    quota_mb = excluded.quota_mb, retention_days = excluded.retention_days, updated_at = now()
RETURNING *;

-- name: ProvisionedOf :one
SELECT * FROM mail_provisioned WHERE user_id = $1;

-- name: AddProvisioned :one
INSERT INTO mail_provisioned (user_id, address, remote_id) VALUES ($1, $2, $3) RETURNING *;

-- name: RetainProvisioned :one
-- The member's account is being deleted: keep the mailbox until then.
UPDATE mail_provisioned SET delete_at = $2 WHERE user_id = $1 RETURNING *;

-- name: SetProvisionedLocked :exec
UPDATE mail_provisioned SET locked = true WHERE id = $1;

-- name: DueProvisioned :many
SELECT * FROM mail_provisioned WHERE delete_at IS NOT NULL AND delete_at <= now() ORDER BY delete_at LIMIT 100;

-- name: UnlockedRetained :many
-- Kept mailboxes not locked yet (the mail server was away at the time).
SELECT * FROM mail_provisioned WHERE delete_at IS NOT NULL AND NOT locked ORDER BY id LIMIT 100;

-- name: DeleteProvisioned :exec
DELETE FROM mail_provisioned WHERE id = $1;

-- name: CountProvisioned :one
SELECT count(*) FILTER (WHERE delete_at IS NULL)::bigint AS active, count(*) FILTER (WHERE delete_at IS NOT NULL)::bigint AS kept
FROM mail_provisioned;

-- name: SetMailInProfile :exec
UPDATE mail_provisioning SET mail_in_profile = $1, updated_at = now();

-- name: AddMailDevicePassword :one
INSERT INTO mail_device_passwords (app_password_id, address, remote_account, credential_id)
VALUES ($1, $2, $3, $4) RETURNING *;

-- name: GoneMailDevicePasswords :many
-- Mailbox passwords whose profile's app password is gone: to revoke.
SELECT * FROM mail_device_passwords WHERE app_password_id IS NULL ORDER BY id LIMIT 100;

-- name: DeleteMailDevicePassword :exec
DELETE FROM mail_device_passwords WHERE id = $1;

-- name: MailDevicePasswordsOf :many
SELECT * FROM mail_device_passwords WHERE app_password_id = $1 ORDER BY id;

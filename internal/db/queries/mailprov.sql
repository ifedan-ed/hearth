-- Mailboxes Hearth makes on Hearth Mail for new members (internal/mailprov).

-- name: MailProvisioning :many
-- No row: never set up.
SELECT * FROM mail_provisioning;

-- name: SaveMailProvisioning :one
INSERT INTO mail_provisioning (id, enabled, reconcile, domain, pattern, quota_mb, retention_days, group_id, updated_at)
VALUES (true, $1, $2, $3, $4, $5, $6, $7, now())
ON CONFLICT (id) DO UPDATE SET enabled = excluded.enabled, reconcile = excluded.reconcile, domain = excluded.domain, pattern = excluded.pattern,
    quota_mb = excluded.quota_mb, retention_days = excluded.retention_days, group_id = excluded.group_id, updated_at = now()
RETURNING *;

-- name: OwnProvisionedOf :one
-- The person's own mailbox (the one made for them or linked by their
-- address; at most one, mail_provisioned_own), not those assigned to them.
SELECT * FROM mail_provisioned WHERE user_id = $1 AND NOT assigned;

-- name: MailboxesOf :many
-- Every mailbox a person owns: their own first, then the assigned ones
-- in the order they were assigned.
SELECT * FROM mail_provisioned WHERE user_id = $1 AND delete_at IS NULL ORDER BY assigned, id;

-- name: ProvisionedByAddress :one
-- A mailbox Hearth records, by its address (lower case).
SELECT * FROM mail_provisioned WHERE address = $1;

-- name: AddProvisioned :one
-- quota_mb: the person's own quota (NULL: the settings'); named_for: their
-- name now (a rename is offered only after it changes); assigned: a
-- further mailbox an admin gave them; password_import: 'waiting' for a
-- mailbox whose own password is to be kept, '' for one Hearth made.
INSERT INTO mail_provisioned (user_id, address, remote_id, quota_mb, named_for, assigned, password_import)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: MoveProvisioned :execrows
-- An admin moved the mailbox to another person: theirs from now, as an
-- assigned one (the person it was made for keeps nothing of it).
UPDATE mail_provisioned SET user_id = sqlc.arg(to_user), assigned = true, named_for = ''
WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(from_user) AND delete_at IS NULL;

-- name: RetainProvisioned :execrows
-- The member's account is being deleted: keep every mailbox they own
-- until then. One moved to another person first is that person's, and is
-- not touched.
UPDATE mail_provisioned SET delete_at = $2 WHERE user_id = $1 AND delete_at IS NULL;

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
-- The server may have taken time to issue this password. Hold the
-- connection through the insert: removal either waits and finds the
-- password in its cleanup, or wins and leaves only a sweep record.
INSERT INTO mail_device_passwords (app_password_id, address, remote_account, credential_id)
VALUES ((SELECT a.id FROM mail_accounts m JOIN app_passwords a ON a.user_id = m.user_id
         WHERE m.id = @account_id::bigint AND m.user_id = @user_id::bigint AND a.id = @app_password_id::bigint
           AND m.auth = 'password' AND lower(m.username) = @address::text
           AND NOT EXISTS (SELECT 1 FROM mail_provisioned p WHERE p.address = @address::text
               AND (m.native OR m.owned) AND (p.user_id IS DISTINCT FROM m.user_id OR p.delete_at IS NOT NULL))
         FOR SHARE OF m, a), @address::text, @remote_account::text, @credential_id::text)
RETURNING *;

-- name: GoneMailDevicePasswords :many
-- Mailbox passwords whose profile's app password is gone: to revoke.
SELECT * FROM mail_device_passwords WHERE app_password_id IS NULL ORDER BY id LIMIT 100;

-- name: DeleteMailDevicePassword :exec
DELETE FROM mail_device_passwords WHERE id = $1;

-- name: MailDevicePasswordsOf :many
SELECT * FROM mail_device_passwords WHERE app_password_id = $1 ORDER BY id;

-- The reconcile (internal/mailprov reconcile.go).

-- name: ReconcilePeople :many
-- Every member with what Hearth knows of their mailbox, in one
-- statement however many people there are: their own mailbox, the one
-- Hearth made or linked (p; the mailboxes an admin assigned to them are
-- AssignedMailboxes'), their native mailbox's address and whether it is
-- signed out, and whether the group rule covers them (in_group is true when no group is set). Guests get
-- no mailbox; an account waiting out its deletion (deleted_at) keeps
-- the one it has.
SELECT u.id, u.username, u.display_name, lower(coalesce(u.email, ''))::text AS email,
       (u.disabled_at IS NOT NULL)::bool AS disabled,
       (sqlc.narg(group_id)::bigint IS NULL OR EXISTS (SELECT 1 FROM group_members g
            WHERE g.group_id = sqlc.narg(group_id)::bigint AND g.user_id = u.id))::bool AS in_group,
       coalesce(p.id, 0)::bigint AS prov_id, coalesce(p.address, '')::text AS prov_address,
       coalesce(p.remote_id, '')::text AS remote_id, p.quota_mb AS own_quota_mb,
       coalesce(p.quota_read, true)::bool AS quota_read,
       coalesce(p.named_for, '')::text AS named_for,
       coalesce(lower(m.username), '')::text AS native_address,
       coalesce(m.needs_signin, false)::bool AS native_signed_out
FROM users u
LEFT JOIN mail_provisioned p ON p.user_id = u.id AND NOT p.assigned
LEFT JOIN mail_accounts m ON m.user_id = u.id AND m.native
WHERE u.kind = 'user'
ORDER BY u.id;

-- name: AssignedMailboxes :many
-- Every mailbox an admin assigned to a person, with its owner and whether
-- Hearth has it connected and signed in in their Mail: the reconcile
-- keeps their marks and addresses in step and connects one that is not
-- (one signed out is connected again with a new sign-in).
SELECT p.id, p.user_id, p.address, p.remote_id, u.username, u.display_name,
       (u.disabled_at IS NOT NULL OR u.kind <> 'user')::bool AS inactive,
       EXISTS (SELECT 1 FROM mail_accounts m WHERE m.user_id = p.user_id AND m.kind = 'jmap' AND lower(m.username) = p.address
               AND NOT m.needs_signin)::bool AS connected
FROM mail_provisioned p JOIN users u ON u.id = p.user_id
WHERE p.assigned AND p.delete_at IS NULL
ORDER BY p.id;

-- name: InProvisioningGroup :one
-- Whether the group rule covers this person (true when no group is set).
SELECT (sqlc.narg(group_id)::bigint IS NULL OR EXISTS (SELECT 1 FROM group_members g
    WHERE g.group_id = sqlc.narg(group_id)::bigint AND g.user_id = sqlc.arg(user_id)::bigint))::bool;

-- name: KeptProvisioned :many
-- Mailboxes of people who are gone (no account any more).
SELECT * FROM mail_provisioned WHERE user_id IS NULL;

-- name: KeepOrphanedProvisioned :execrows
-- A mailbox whose account went without its keeping being recorded (the
-- deletion's step failed): kept from now, as a departure is.
UPDATE mail_provisioned SET delete_at = $1 WHERE user_id IS NULL AND delete_at IS NULL;

-- name: AddKeptProvisioned :one
-- A mailbox on the mail server whose Hearth person is gone, found by
-- the reconcile: kept until delete_at and locked by the hourly round.
INSERT INTO mail_provisioned (user_id, address, remote_id, delete_at) VALUES (NULL, $1, $2, $3) RETURNING *;

-- name: DeletedUserIDs :many
-- Which of these account ids the audit log shows deleted: the proof the
-- reconcile needs before it treats a mailbox as a gone person's.
SELECT DISTINCT target_id FROM audit_log
WHERE action = 'admin.user_deleted' AND target_type = 'user' AND target_id = ANY(@ids::text[]);

-- name: SetProvisionedNamedFor :exec
UPDATE mail_provisioned SET named_for = $2 WHERE id = $1;

-- name: SetProvisionedAddress :exec
-- The mailbox was renamed: its new address, named for the person now.
UPDATE mail_provisioned SET address = $2, named_for = $3 WHERE id = $1;

-- name: SetProvisionedRemote :exec
-- The mailbox was made again on the mail server (it was gone there).
UPDATE mail_provisioned SET remote_id = $2 WHERE id = $1;

-- name: SetProvisionedQuota :execrows
-- An admin set this person's own quota (NULL: back to the settings').
UPDATE mail_provisioned SET quota_mb = $2, quota_read = true WHERE remote_id = $1 AND user_id IS NOT NULL;

-- name: SetProvisionedQuotaRead :exec
-- A row from before quota_mb: the quota its mailbox has on the server,
-- kept as the person's own when it is not the settings' (NULL).
UPDATE mail_provisioned SET quota_mb = $2, quota_read = true WHERE id = $1;


-- name: ProvisionedByRemoteID :one
SELECT * FROM mail_provisioned WHERE remote_id = $1;

-- name: SaveMailReconcile :exec
INSERT INTO mail_reconcile (id, at, report) VALUES (true, $1, $2)
ON CONFLICT (id) DO UPDATE SET at = excluded.at, report = excluded.report;

-- name: MailReconcile :many
-- No row: never run.
SELECT * FROM mail_reconcile;

-- name: RenameNativeMailbox :execrows
-- The mailbox Hearth keeps connected for the person (native, or assigned
-- to them) follows its new address (the same mailbox on the mail server,
-- the same sealed password).
UPDATE mail_accounts SET username = sqlc.arg(address), error = '', needs_signin = false, updated_at = now()
WHERE user_id = sqlc.arg(user_id) AND (native OR owned) AND lower(username) = lower(sqlc.arg(old)::text);

-- name: RenameMailDevicePasswords :exec
-- Phone profiles' mailbox passwords are listed under the new address.
UPDATE mail_device_passwords SET address = sqlc.arg(address) WHERE lower(address) = lower(sqlc.arg(old)::text);

-- name: GroupExists :one
SELECT EXISTS (SELECT 1 FROM groups WHERE id = $1);

-- name: FillProvisionedNamedFor :exec
-- Mailboxes from before named_for existed take the person's name now,
-- in one statement (the first reconcile after the migration).
UPDATE mail_provisioned p SET named_for = left(coalesce(nullif(u.display_name, ''), u.username), 128)
FROM users u WHERE p.user_id = u.id AND p.named_for = '';

-- name: NativeAddresses :many
-- Every native mailbox's address with its owner, guests included: the
-- reconcile links by an address only when it is one person's.
SELECT user_id, lower(username)::text AS address FROM mail_accounts WHERE native;

-- Mail passwords from before (internal/mailprov passwordimport.go,
-- migration 00199).

-- name: WaitMailPasswordImport :exec
-- A mailbox linked or assigned to its person: its password is to be
-- imported. One already imported stays so (revoking never brings it back).
UPDATE mail_provisioned SET password_import = 'waiting', password_format = ''
WHERE id = $1 AND password_import <> 'imported';

-- name: MailPasswordImportsToDo :many
-- Waiting, and not imported last time (the hash may have changed since);
-- only mailboxes that have an owner and are not kept for deletion.
SELECT * FROM mail_provisioned
WHERE password_import IN ('waiting', 'unsupported') AND user_id IS NOT NULL AND delete_at IS NULL ORDER BY id LIMIT 500;

-- name: SetMailPasswordImport :execrows
-- Never over an import already done: the caller's insert of the app
-- password is in the same transaction and goes only when this wrote.
UPDATE mail_provisioned SET password_import = $2, password_format = $3
WHERE id = $1 AND password_import <> 'imported';

-- name: MailPasswordImportCounts :one
SELECT count(*) FILTER (WHERE password_import = 'imported')::bigint AS imported,
       count(*) FILTER (WHERE password_import = 'waiting')::bigint AS waiting
FROM mail_provisioned WHERE user_id IS NOT NULL AND delete_at IS NULL;

-- name: MailPasswordsNotImported :many
-- For the admin: which mailboxes' passwords were not imported, and why.
SELECT p.user_id, p.address, p.password_format AS format, u.username
FROM mail_provisioned p JOIN users u ON u.id = p.user_id
WHERE p.password_import = 'unsupported' AND p.delete_at IS NULL ORDER BY p.address LIMIT 500;

-- name: DetachDevicePasswordsOf :many
-- A disabled person's phone passwords, but for the mailboxes the mail
-- server itself now lets nobody sign in to.
UPDATE mail_device_passwords d SET app_password_id = NULL
FROM app_passwords a
WHERE a.id = d.app_password_id AND a.user_id = @user_id::bigint AND lower(d.address) <> ALL(@shut::text[])
RETURNING d.*;

-- name: DetachMailDevicePasswords :many
-- A new owner's phone can already be set up when cleanup starts.
-- Leave it connected. The sweep retries any failed revocations.
UPDATE mail_device_passwords d SET app_password_id = NULL
WHERE lower(d.address) = @address::text AND NOT EXISTS (
    SELECT 1 FROM app_passwords a WHERE a.id = d.app_password_id AND a.user_id = @keep_user::bigint)
RETURNING *;

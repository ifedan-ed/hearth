-- name: PoliciesFor :many
-- The policies covering a person: everyone's and their groups', with the
-- instance's allowed ways (one statement at sign-in).
SELECT p.group_id, p.two_factor, p.grace_signins, p.grace_days, p.idle_minutes, p.max_hours, p.sso_only, p.mail_mode, p.mail_domains, p.e2ee,
    p.no_links, p.link_password, p.link_days, p.no_federation, p.no_guests, p.audit_reads, p.keep_days,
    p.copilot_off, p.ai_models, p.no_web_search, p.ai_off_areas, p.watermark_links, p.watermark_views, p.watermark_office, p.no_publish,
    (SELECT s.methods FROM security_settings s)::text[] AS methods
FROM security_policies p
WHERE p.group_id IS NULL
   OR p.group_id IN (SELECT m.group_id FROM group_members m WHERE m.user_id = $1);

-- name: ListPolicies :many
SELECT p.*, coalesce(g.name, '')::text AS group_name
FROM security_policies p LEFT JOIN groups g ON g.id = p.group_id
ORDER BY p.group_id NULLS FIRST, lower(g.name);

-- name: GetPolicyByGroup :one
SELECT * FROM security_policies WHERE group_id IS NOT DISTINCT FROM sqlc.narg(group_id);

-- name: InsertPolicy :one
INSERT INTO security_policies (group_id, two_factor, grace_signins, grace_days, idle_minutes, max_hours, sso_only, mail_mode, mail_domains, e2ee,
    no_links, link_password, link_days, no_federation, no_guests, audit_reads, keep_days,
    copilot_off, ai_models, no_web_search, ai_off_areas, watermark_links, watermark_views, watermark_office, no_publish)
VALUES (sqlc.narg(group_id), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24) RETURNING *;

-- name: UpdatePolicy :one
UPDATE security_policies SET two_factor = $2, grace_signins = $3, grace_days = $4, idle_minutes = $5, max_hours = $6, sso_only = $7, mail_mode = $8, mail_domains = $9, e2ee = $10,
    no_links = $11, link_password = $12, link_days = $13, no_federation = $14, no_guests = $15, audit_reads = $16, keep_days = $17,
    copilot_off = $18, ai_models = $19, no_web_search = $20, ai_off_areas = $21,
    watermark_links = $22, watermark_views = $23, watermark_office = $24, no_publish = $25, updated_at = now()
WHERE id = $1 RETURNING *;

-- name: DeletePolicy :one
DELETE FROM security_policies WHERE group_id IS NOT DISTINCT FROM sqlc.narg(group_id) RETURNING *;

-- name: SecurityMethods :many
-- No row: the ways were never chosen (orgpolicy.DefaultMethods).
SELECT methods FROM security_settings;

-- name: SetSecurityMethods :exec
INSERT INTO security_settings (id, methods) VALUES (true, $1)
ON CONFLICT (id) DO UPDATE SET methods = excluded.methods;

-- name: CountGrace :one
-- One more sign-in in a person's grace period (the period begins now on
-- the first), answering where it stands.
INSERT INTO two_factor_grace (user_id, signins) VALUES ($1, 1)
ON CONFLICT (user_id) DO UPDATE SET signins = two_factor_grace.signins + 1
RETURNING first_at, signins;

-- name: Grace :one
-- Where a person's grace period stands, counting nothing.
SELECT first_at, signins FROM two_factor_grace WHERE user_id = $1;

-- name: EndGrace :exec
DELETE FROM two_factor_grace WHERE user_id = $1;

-- name: SpendGrace :exec
-- No grace left: the next sign-in asks for setup at once (an admin's
-- two-factor reset, an invited account).
INSERT INTO two_factor_grace (user_id, first_at, signins) VALUES ($1, now() - interval '100 years', 100000)
ON CONFLICT (user_id) DO UPDATE SET first_at = excluded.first_at, signins = excluded.signins;

-- name: SetEmailCode :exec
UPDATE users SET email_code_at = now(), updated_at = now() WHERE id = $1;

-- name: ClearEmailCode :exec
UPDATE users SET email_code_at = NULL WHERE id = $1;

-- name: PlainTopFolders :one
-- How many folders at the top of the covered people's own files are not
-- end to end (Administration, Security, under an encryption policy): an
-- encryption policy applies to new folders only, and what was made
-- before is moved by its owners, never encrypted behind their backs.
-- Everyone's (no group) covers every member; guests are never covered.
SELECT count(*) FROM users u
JOIN fs_entries r ON r.storage_key = 'home:' || u.id AND r.path = ''
JOIN fs_entries c ON c.parent_id = r.id AND c.is_dir
WHERE u.kind <> 'guest'
  AND (sqlc.narg(group_id)::bigint IS NULL OR u.id IN (SELECT m.user_id FROM group_members m WHERE m.group_id = sqlc.narg(group_id)))
  AND NOT EXISTS (SELECT 1 FROM crypt_folders f WHERE f.entry_id = c.id AND f.mode = 'e2ee');

-- name: LinksStopped :one
-- How many links of the covered people a sharing policy stops (file
-- links and links by mail, end-to-end links, and Tables', Forms' and
-- Spaces' links), for
-- Administration, Security: listed before they stop. $2 no links at all;
-- $3 links need a password; $4 links end within so many days (0: no
-- limit); no_publish: no space published to the web. Everyone's (no group) covers every member.
WITH covered AS (
    SELECT u.id FROM users u
    WHERE u.kind <> 'guest'
      AND (sqlc.narg(group_id)::bigint IS NULL OR u.id IN (SELECT m.user_id FROM group_members m WHERE m.group_id = sqlc.narg(group_id)))
), links AS (
    SELECT s.password_hash IS NOT NULL AS pw, s.created_at, s.expires_at, false AS pub FROM shares s
    WHERE s.share_type IN ('link', 'email') AND s.owner_id IN (SELECT id FROM covered)
      AND (s.expires_at IS NULL OR s.expires_at > now())
    UNION ALL
    SELECT l.password_hash IS NOT NULL, l.created_at, l.expires_at, l.kind IN ('space', 'wiki', 'page') FROM public_links l
    WHERE l.created_by IN (SELECT id FROM covered) AND (l.expires_at IS NULL OR l.expires_at > now())
    UNION ALL
    SELECT e.salt IS NOT NULL, e.created_at, e.expires_at, false FROM e2ee_links e
    WHERE e.created_by IN (SELECT id FROM covered) AND (e.expires_at IS NULL OR e.expires_at > now())
)
SELECT count(*) FROM links
WHERE sqlc.arg(no_links)::boolean
   OR (sqlc.arg(no_publish)::boolean AND pub)
   OR (sqlc.arg(need_password)::boolean AND NOT pw)
   OR (sqlc.arg(days)::int > 0 AND (expires_at IS NULL OR expires_at > created_at + make_interval(days => sqlc.arg(days)::int)));

-- Orders the changes of who an encryption policy covers (a saved or
-- removed policy, a group's members), so each reads the last one's result
-- (internal/orgpolicy e2eefeed.go).
-- name: LockE2EECoverage :exec
SELECT pg_advisory_xact_lock(hashtext('hearth-e2ee-coverage'));

-- The encryption policies covering each of some people (everyone, a
-- group's members, or the ids given), for the feed's policy items
-- (internal/orgpolicy e2eefeed.go): the distinct values of everyone's and
-- their groups' policies that set one. Guests are never covered. Run
-- before and after a change in its transaction; an admin's change only.
-- name: E2EEOfPeople :many
SELECT u.id, coalesce(array_agg(DISTINCT p.e2ee) FILTER (WHERE p.e2ee IS NOT NULL), '{}')::text[] AS modes
FROM users u
LEFT JOIN security_policies p ON p.e2ee <> ''
    AND (p.group_id IS NULL OR p.group_id IN (SELECT m.group_id FROM group_members m WHERE m.user_id = u.id))
WHERE u.kind <> 'guest'
  AND (sqlc.arg(everyone)::boolean
       OR u.id = ANY(sqlc.arg(user_ids)::bigint[])
       OR u.id IN (SELECT m.user_id FROM group_members m WHERE m.group_id = sqlc.narg(group_id)::bigint))
GROUP BY u.id
ORDER BY u.id;

-- Signing (internal/signing).

-- name: GetSigningCA :one
SELECT * FROM signing_ca WHERE id;

-- name: CreateSigningCA :one
INSERT INTO signing_ca (cert_der, key_sealed) VALUES ($1, $2)
ON CONFLICT (id) DO NOTHING RETURNING *;

-- name: NextCRLNumber :one
UPDATE signing_ca SET crl_number = crl_number + 1 WHERE id RETURNING crl_number;

-- name: AddSigningCert :one
INSERT INTO signing_certs (kind, user_id, email, serial, cert_der, key_sealed, not_after)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: PersonalSigningCert :one
SELECT * FROM signing_certs
WHERE kind = 'personal' AND user_id = $1 AND revoked_at IS NULL AND not_after > now()
ORDER BY created_at DESC LIMIT 1;

-- name: SealSigningCert :one
SELECT * FROM signing_certs
WHERE kind = 'seal' AND revoked_at IS NULL AND not_after > now() + interval '30 days'
ORDER BY created_at DESC LIMIT 1;

-- name: RevokePersonalSigningCerts :execrows
UPDATE signing_certs SET revoked_at = now()
WHERE kind = 'personal' AND user_id = $1 AND revoked_at IS NULL;

-- name: RevokeUserSigningCerts :exec
-- A deleted account's certificates: revoked, and of each only the serial
-- (for the revocation list) is kept: no key, no name, no address.
UPDATE signing_certs SET revoked_at = coalesce(revoked_at, now()), key_sealed = ''::bytea, cert_der = ''::bytea, email = ''
WHERE user_id = $1;

-- name: DropSigningKey :exec
-- A one-time signer certificate's key, once its one signature is made.
UPDATE signing_certs SET key_sealed = ''::bytea WHERE id = $1;

-- name: RevokedSigningCerts :many
SELECT serial, revoked_at FROM signing_certs WHERE revoked_at IS NOT NULL ORDER BY id;

-- name: ListSignatureMarks :many
SELECT id, user_id, role, source, is_default, created_at FROM signature_marks
WHERE user_id = $1 ORDER BY role, is_default DESC, created_at DESC;

-- name: GetSignatureMark :one
SELECT * FROM signature_marks WHERE id = $1 AND user_id = $2;

-- name: DefaultSignatureMark :one
SELECT * FROM signature_marks WHERE user_id = $1 AND role = $2
ORDER BY is_default DESC, created_at DESC LIMIT 1;

-- name: CountSignatureMarks :one
SELECT count(*) FROM signature_marks WHERE user_id = $1;

-- name: AddSignatureMark :one
INSERT INTO signature_marks (user_id, role, source, png, is_default)
VALUES ($1, $2, $3, $4, NOT EXISTS (SELECT 1 FROM signature_marks m WHERE m.user_id = $1 AND m.role = $2))
RETURNING id, user_id, role, source, is_default, created_at;

-- name: SetDefaultSignatureMark :execrows
UPDATE signature_marks AS t SET is_default = (t.id = $1)
WHERE t.user_id = $2 AND t.role = (SELECT m.role FROM signature_marks m WHERE m.id = $1 AND m.user_id = $2);

-- name: DeleteSignatureMark :execrows
DELETE FROM signature_marks WHERE id = $1 AND user_id = $2;

-- name: CreateSignRequest :one
INSERT INTO sign_requests (owner_id, file_id, folder, name, message, ordered, doc, doc_sha256, original_sha256, expires_at, remind_days)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8, $9, $10) RETURNING id;

-- name: GetSignRequest :one
SELECT id, owner_id, file_id, folder, name, message, ordered, status, doc_sha256, original_sha256,
       expires_at, remind_days, result_path, certificate_path, created_at, sent_at, finished_at,
       archive, record_sha256, trail_head, archive_due, legal_hold
FROM sign_requests WHERE id = $1;

-- name: GetSignRequestForUpdate :one
SELECT * FROM sign_requests WHERE id = $1 FOR UPDATE;

-- name: SignRequestDoc :one
SELECT doc, doc_sha256 FROM sign_requests WHERE id = $1;

-- name: ListSentRequests :many
SELECT id, owner_id, file_id, folder, name, message, ordered, status, doc_sha256, original_sha256,
       expires_at, remind_days, result_path, certificate_path, created_at, sent_at, finished_at,
       archive, record_sha256, trail_head, archive_due, legal_hold
FROM sign_requests WHERE owner_id = $1 ORDER BY created_at DESC LIMIT 200;

-- Open requests other people sent for signing on files that are this
-- person's to look after: in their home, or in a library of a space they
-- manage.
-- name: OthersRequestsOnFiles :many
SELECT r.id, r.name, r.sent_at, r.expires_at, e.name AS file_name,
       COALESCE(NULLIF(u.display_name, ''), u.username)::text AS sender,
       (SELECT count(*) FROM sign_signers s WHERE s.request_id = r.id)::bigint AS signers,
       (SELECT count(*) FROM sign_signers s WHERE s.request_id = r.id AND s.status = 'signed')::bigint AS signed
FROM sign_requests r JOIN fs_entries e ON e.id = r.file_id JOIN users u ON u.id = r.owner_id
WHERE r.status = 'active' AND r.owner_id <> sqlc.arg(user_id)::bigint
  AND (e.storage_key = 'home:' || sqlc.arg(user_id)::bigint::text
       OR EXISTS (SELECT 1 FROM space_libraries l JOIN spaces sp ON sp.id = l.space_id
                  JOIN acl_grants g ON g.scope_id = COALESCE(l.scope_id, sp.scope_id) AND g.level = 3
                  WHERE l.storage_key = e.storage_key AND (
                      (g.kind = 'user' AND g.principal_id = sqlc.arg(user_id)::bigint)
                      OR (g.kind = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint))
                      OR (g.kind = 'team' AND g.principal_id IN (SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint))
                      OR (g.kind = 'team_admins' AND g.principal_id IN (
                              SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint AND role IN ('owner', 'admin'))))))
ORDER BY r.sent_at DESC;

-- name: ListInboxRequests :many
SELECT r.id AS request_id, r.name, r.status AS request_status, r.owner_id, r.expires_at, r.sent_at,
       s.id AS signer_id, s.status AS signer_status, s.signed_at
FROM sign_signers s JOIN sign_requests r ON r.id = s.request_id
WHERE s.user_id = $1 AND r.status <> 'draft'
ORDER BY (s.status = 'pending') DESC, r.sent_at DESC LIMIT 200;

-- name: SetSignRequestStatus :exec
UPDATE sign_requests SET status = $2,
    sent_at = CASE WHEN $2 = 'active' THEN now() ELSE sent_at END,
    finished_at = CASE WHEN $2 IN ('completed', 'declined', 'cancelled', 'expired') THEN now() ELSE finished_at END
WHERE id = $1;

-- name: SetSignRequestDoc :exec
UPDATE sign_requests SET doc = $2, doc_sha256 = $3, evidence_certs = evidence_certs || sqlc.arg(certs)::bytea[] WHERE id = $1;

-- name: SignRequestEvidence :one
SELECT evidence_certs FROM sign_requests WHERE id = $1;

-- name: SetSignRequestResult :exec
UPDATE sign_requests SET result_path = $2, certificate_path = $3 WHERE id = $1;

-- name: DueSignRequests :many
SELECT id FROM sign_requests WHERE status = 'active' AND expires_at IS NOT NULL AND expires_at <= now();

-- name: DeleteSignRequest :exec
DELETE FROM sign_requests WHERE id = $1;

-- name: AddSigner :one
INSERT INTO sign_signers (request_id, position, user_id, name, email, token_hash, verify_method)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: ListSigners :many
SELECT * FROM sign_signers WHERE request_id = $1 ORDER BY position;

-- name: SignersOutOfTheWay :exec
-- Making room at a position in the order (a signer added late): everyone
-- from there on moves to a negative place first, as the request's
-- (request, position) key is checked row by row, then SignersBackOneLater
-- puts them back one later.
UPDATE sign_signers SET position = -(position + 1) WHERE request_id = $1 AND position >= $2;

-- name: SignersBackOneLater :exec
UPDATE sign_signers SET position = -position WHERE request_id = $1 AND position < 0;

-- name: AssignPlaceholder :execrows
-- A placeholder signer (status unassigned) given to a person; their turn
-- is worked out by the caller.
UPDATE sign_signers SET user_id = $2, name = $3, email = $4, verify_method = $5, status = 'waiting'
WHERE id = $1 AND status = 'unassigned';

-- name: DeletePlaceholder :execrows
DELETE FROM sign_signers WHERE id = $1 AND status = 'unassigned';

-- name: SignerByToken :one
SELECT * FROM sign_signers WHERE token_hash = $1;

-- name: GetSigner :one
SELECT * FROM sign_signers WHERE id = $1;

-- name: SetSignerStatus :exec
UPDATE sign_signers SET status = $2, declined_reason = $3,
    signed_at = CASE WHEN $2 = 'signed' THEN now() ELSE signed_at END
WHERE id = $1;

-- name: SetSignerToken :exec
UPDATE sign_signers SET token_hash = $2 WHERE id = $1;

-- name: SignerReminded :exec
UPDATE sign_signers SET last_reminded_at = now() WHERE id = $1;

-- name: AddSignField :one
INSERT INTO sign_fields (request_id, signer_id, kind, page, x, y, w, h, label, rules)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING *;

-- name: ListSignFields :many
SELECT * FROM sign_fields WHERE request_id = $1 ORDER BY signer_id, page, id;

-- name: SetSignFieldValue :exec
UPDATE sign_fields SET value = $3 WHERE id = $1 AND signer_id = $2;

-- name: AddSignEvent :exec
INSERT INTO sign_events (request_id, signer_id, at, kind, actor, ip, user_agent, sha256_before, sha256_after, detail, seq, prev_hash, hash)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);

-- name: ListSignEvents :many
SELECT * FROM sign_events WHERE request_id = $1 ORDER BY seq;

-- name: LockSignRequest :one
-- Taken before every event is added, so a request's events are written
-- one at a time and each follows the last (the hash chain).
SELECT id FROM sign_requests WHERE id = $1 FOR UPDATE;

-- name: LastSignEvent :one
SELECT * FROM sign_events WHERE request_id = $1 ORDER BY seq DESC LIMIT 1;

-- name: SignEventHashSQL :one
-- The trail's hash rule as the database computes it (migration 35), so
-- tests can hold the Go rule to it.
SELECT sign_event_hash(sqlc.arg(prev)::text, sqlc.arg(request)::bigint, sqlc.arg(seq)::integer, sqlc.arg(at)::timestamptz,
    sqlc.arg(kind)::text, sqlc.arg(actor)::text, sqlc.narg(signer)::bigint, sqlc.arg(ip)::text, sqlc.arg(user_agent)::text,
    sqlc.arg(sha256_before)::text, sqlc.arg(sha256_after)::text, sqlc.arg(detail)::text)::text;

-- name: GetSigningSettings :one
SELECT * FROM signing_settings WHERE id;

-- name: EnsureSigningSettings :exec
INSERT INTO signing_settings DEFAULT VALUES ON CONFLICT (id) DO NOTHING;

-- name: SetSigningSettings :one
UPDATE signing_settings SET disclosure = $1, archive = $2, keep_completed_days = $3, keep_closed_days = $4,
    keep_evidence_days = $5, qtsp_url = $6, qtsp_client_id = $7, qtsp_secret_sealed = $8, mail_wording = $9, updated_at = now()
WHERE id RETURNING *;

-- name: AddDisclosure :exec
INSERT INTO sign_disclosures (sha256, text) VALUES ($1, $2) ON CONFLICT (sha256) DO NOTHING;

-- name: GetDisclosure :one
SELECT text FROM sign_disclosures WHERE sha256 = $1;

-- name: SetSignerConsent :exec
UPDATE sign_signers SET consented_at = $2, consent_sha256 = $3 WHERE id = $1;

-- name: SetSignerVerified :exec
UPDATE sign_signers SET verified_at = $2, verify_detail = $3, browser_hash = $4 WHERE id = $1;

-- name: SetSignerPaper :exec
UPDATE sign_signers SET paper_requested_at = $2 WHERE id = $1;

-- name: AddSignCode :one
INSERT INTO sign_codes (signer_id, code_hash, destination, sent_at, expires_at) VALUES ($1, $2, $3, $4, $5) RETURNING *;

-- name: LatestSignCode :one
SELECT * FROM sign_codes WHERE signer_id = $1 ORDER BY sent_at DESC, id DESC LIMIT 1;

-- name: FailSignCode :exec
UPDATE sign_codes SET failures = failures + 1 WHERE id = $1;

-- name: UseSignCode :exec
UPDATE sign_codes SET used_at = $2 WHERE id = $1;

-- name: DeleteSignEvidence :execrows
-- Identity evidence of requests closed before the cutoff (not on hold).
DELETE FROM sign_codes c USING sign_signers s, sign_requests r
WHERE c.signer_id = s.id AND s.request_id = r.id AND r.finished_at < $1 AND NOT r.legal_hold;

-- name: SetSignRequestRecord :exec
UPDATE sign_requests SET record = $2, record_sha256 = $3, trail_head = $4 WHERE id = $1;

-- name: SignRequestRecord :one
SELECT record, record_sha256 FROM sign_requests WHERE id = $1;

-- name: SetSignRequestArchive :exec
UPDATE sign_requests SET archive = $2, archive_due = $3 WHERE id = $1;

-- name: DueArchives :many
SELECT id FROM sign_requests WHERE status = 'completed' AND archive AND archive_due IS NOT NULL AND archive_due <= $1
ORDER BY archive_due LIMIT 50;

-- name: SetLegalHold :exec
UPDATE sign_requests SET legal_hold = $2 WHERE id = $1;

-- name: PastRetention :many
-- Requests whose keeping period is over: completed ones finished before
-- completed_before, other closed ones before closed_before (a NULL cutoff:
-- kept for ever). Never one on legal hold, never an open one.
SELECT id, owner_id, name, status FROM sign_requests
WHERE NOT legal_hold AND finished_at IS NOT NULL AND (
    (status = 'completed' AND finished_at < sqlc.narg(completed_before)::timestamptz) OR
    (status IN ('declined', 'cancelled', 'expired') AND finished_at < sqlc.narg(closed_before)::timestamptz))
ORDER BY finished_at LIMIT 500;

-- name: ClearSignBrowserProofs :execrows
-- The browsers' proofs of a passed code check, with the other identity
-- evidence of requests closed before the cutoff (not on hold).
UPDATE sign_signers s SET browser_hash = NULL FROM sign_requests r
WHERE s.request_id = r.id AND s.browser_hash IS NOT NULL AND r.finished_at < $1 AND NOT r.legal_hold;

-- name: MarkSignerVerified :execrows
-- A link or account check passed for the first time (once: two tabs
-- opening the link together record it once).
UPDATE sign_signers SET verified_at = $2, verify_detail = $3 WHERE id = $1 AND verified_at IS NULL;

-- name: UnfinishedSignRequests :many
-- Requests whose closing work is not all done (signing.finish): a closed
-- one with no sealed record, a completed one whose copies were never
-- saved, and an active one every signer has signed (the completion
-- itself stopped part-way).
SELECT r.id, r.status, r.name, r.record_sha256 = '' AS no_record, r.result_path = '' AS no_copies
FROM sign_requests r
WHERE (r.status IN ('completed', 'declined', 'cancelled', 'expired') AND r.record_sha256 = '')
   OR (r.status = 'completed' AND r.result_path = '')
   OR (r.status = 'active'
       AND EXISTS (SELECT 1 FROM sign_signers s WHERE s.request_id = r.id)
       AND NOT EXISTS (SELECT 1 FROM sign_signers s WHERE s.request_id = r.id AND s.status <> 'signed'))
ORDER BY r.id;

-- Drafts (drafts.go): requests being prepared, their owner's only.

-- name: CreateSignDraft :one
INSERT INTO sign_drafts (owner_id, file_id, name, body) VALUES ($1, $2, $3, $4) RETURNING *;

-- name: UpdateSignDraft :one
UPDATE sign_drafts SET name = $3, body = $4, updated_at = now()
WHERE id = $1 AND owner_id = $2 RETURNING *;

-- name: GetSignDraft :one
SELECT * FROM sign_drafts WHERE id = $1 AND owner_id = $2;

-- name: ListSignDrafts :many
SELECT id, owner_id, file_id, name, created_at, updated_at FROM sign_drafts
WHERE owner_id = $1 ORDER BY updated_at DESC LIMIT 200;

-- name: DeleteSignDraft :execrows
DELETE FROM sign_drafts WHERE id = $1 AND owner_id = $2;

-- Requests sent and still waited for, by who sent them (Administration,
-- Apps, before signing is switched off).
-- name: OpenSignRequests :many
SELECT owner_id, count(*) AS open FROM sign_requests WHERE status = 'active' GROUP BY owner_id;

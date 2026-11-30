-- +goose Up
-- Signing to the legal requirements docs/signing-legal.md sets out: the
-- instance's signing settings (the consent disclosure, archive timestamps,
-- retention, a remote signing service), each signer's consent and identity
-- check, a hash-chained audit trail, the sealed signing record, archive
-- timestamps (PAdES B-LTA) and their renewal, and legal holds.

-- The admins' signing settings, one row, every value explicit.
-- disclosure: what a signer reads and agrees to before signing
-- electronically (ESIGN 7001(c) asks for these points; docs/signing-legal.md).
-- archive: 'all' gives every completed document and record an archive
-- timestamp (B-LTA), renewed before it ages; 'none' stops at B-LT.
-- keep_*_days: how long Hearth keeps its own record of a request (0:
-- forever): completed ones; declined, cancelled or expired ones; and the
-- identity evidence (the codes sent, where to, attempts) after a request
-- closes. A legal hold keeps a request whatever these say.
-- qtsp_*: a remote signing service speaking the Cloud Signature Consortium
-- API (empty: none); the secret is sealed with the master key.
CREATE TABLE signing_settings (
    id                  boolean PRIMARY KEY DEFAULT true CHECK (id),
    disclosure          text NOT NULL CHECK (length(disclosure) BETWEEN 1 AND 8000) DEFAULT
'You are asked to sign this document electronically. Choosing Agree means you agree to receive and sign this document electronically instead of on paper. This agreement covers this document only.

Paper: you may ask to sign on paper instead. Choose "Ask for paper instead" and the sender is told. Hearth charges nothing for this; ask the sender about any fee of theirs.

Withdrawing: until you sign, you may withdraw by choosing Decline, and the sender is told. Withdrawing does not undo a signature already made.

What you need: a device with a current web browser that can show PDF files, and the email address the sender has for you. To keep a copy you need to be able to download or print a PDF.

Your copy: when everyone has signed, the signed document and its signing record are sent to you by email and can be downloaded from this page.

Changes: if your email address changes, tell the sender.',
    archive             text NOT NULL DEFAULT 'all' CHECK (archive IN ('all', 'none')),
    keep_completed_days integer NOT NULL DEFAULT 3650 CHECK (keep_completed_days BETWEEN 0 AND 36500),
    keep_closed_days    integer NOT NULL DEFAULT 365 CHECK (keep_closed_days BETWEEN 0 AND 36500),
    keep_evidence_days  integer NOT NULL DEFAULT 90 CHECK (keep_evidence_days BETWEEN 0 AND 36500),
    qtsp_url            text NOT NULL DEFAULT '' CHECK (qtsp_url = '' OR qtsp_url LIKE 'https://%'),
    qtsp_client_id      text NOT NULL DEFAULT '',
    qtsp_secret_sealed  bytea NOT NULL DEFAULT ''::bytea,
    updated_at          timestamptz NOT NULL DEFAULT now()
);
INSERT INTO signing_settings DEFAULT VALUES;

-- Every disclosure text a signer agreed to, by its SHA-256, kept as shown
-- (the setting can change later; the record must say what was agreed).
CREATE TABLE sign_disclosures (
    sha256      text PRIMARY KEY,
    text        text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- A request's record: archive (it got an archive timestamp and is renewed),
-- the sealed signing record (the completion certificate PDF with the
-- audit trail inside, Hearth's own copy), the trail's last hash when it was
-- sealed, when the archive timestamp must next be renewed, and a legal
-- hold that keeps the request from deletion.
ALTER TABLE sign_requests
    ADD COLUMN archive        boolean NOT NULL DEFAULT false,
    ADD COLUMN record         bytea,
    ADD COLUMN record_sha256  text NOT NULL DEFAULT '',
    ADD COLUMN trail_head     text NOT NULL DEFAULT '',
    ADD COLUMN archive_due    timestamptz,
    ADD COLUMN legal_hold     boolean NOT NULL DEFAULT false;
CREATE INDEX sign_requests_archive_due ON sign_requests (archive_due) WHERE archive_due IS NOT NULL;
CREATE INDEX sign_requests_finished ON sign_requests (finished_at) WHERE finished_at IS NOT NULL AND NOT legal_hold;

-- Each signer's identity check, chosen by the sender: link (holding the
-- mailed link), email_code (a code mailed to them, typed on the page) or
-- account (signed in to Hearth as that account). verified_at and
-- verify_detail record the result; browser_hash binds a code check to the
-- browser that passed it (a cookie), so a forwarded link alone does not
-- open the document. consented_at and consent_sha256: the disclosure they
-- agreed to. paper_requested_at: they asked to sign on paper.
ALTER TABLE sign_signers
    ADD COLUMN verify_method      text NOT NULL DEFAULT 'link' CHECK (verify_method IN ('link', 'email_code', 'account')),
    ADD COLUMN verified_at        timestamptz,
    ADD COLUMN verify_detail      text NOT NULL DEFAULT '',
    ADD COLUMN browser_hash       bytea,
    ADD COLUMN consented_at       timestamptz,
    ADD COLUMN consent_sha256     text NOT NULL DEFAULT '',
    ADD COLUMN paper_requested_at timestamptz;

-- The one-time codes mailed to signers: the code's keyed hash (never the
-- code), where it went, its expiry and failed tries. Identity evidence:
-- removed keep_evidence_days after the request closes.
CREATE TABLE sign_codes (
    id           bigserial PRIMARY KEY,
    signer_id    bigint NOT NULL REFERENCES sign_signers (id) ON DELETE CASCADE,
    code_hash    bytea NOT NULL,
    destination  text NOT NULL,
    sent_at      timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    used_at      timestamptz,
    failures     integer NOT NULL DEFAULT 0
);
CREATE INDEX sign_codes_signer ON sign_codes (signer_id, sent_at DESC);

-- The audit trail becomes a hash chain: each event's hash covers the one
-- before it, so changing, removing or reordering any event shows
-- (internal/signing/trail has the exact rule; this function is the same
-- rule in SQL, used here for the events written before the chain and kept
-- so the database can check a trail itself).
ALTER TABLE sign_events
    ADD COLUMN seq       integer,
    ADD COLUMN prev_hash text NOT NULL DEFAULT '',
    ADD COLUMN hash      text NOT NULL DEFAULT '';

-- +goose StatementBegin
CREATE FUNCTION sign_event_hash(prev text, request bigint, seq integer, at timestamptz, kind text, actor text,
                                signer bigint, ip text, user_agent text, sha256_before text, sha256_after text, detail text)
RETURNS text LANGUAGE sql STABLE AS $$
    SELECT encode(sha256(convert_to(
        E'hearth-signing-trail-v1\n' ||
        string_agg(octet_length(f) || ':' || f || E'\n', '' ORDER BY n), 'UTF8')), 'hex')
    FROM unnest(ARRAY[prev, request::text, seq::text,
                      to_char(at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
                      kind, actor, coalesce(signer::text, ''), ip, user_agent, sha256_before, sha256_after, detail])
         WITH ORDINALITY AS t(f, n)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
DECLARE
    e record;
    last_req bigint := 0;
    n integer := 0;
    prev text := '';
BEGIN
    FOR e IN SELECT * FROM sign_events ORDER BY request_id, id LOOP
        IF e.request_id <> last_req THEN
            last_req := e.request_id;
            n := 0;
            prev := '';
        END IF;
        n := n + 1;
        UPDATE sign_events SET seq = n, prev_hash = prev,
            hash = sign_event_hash(prev, e.request_id, n, e.at, e.kind, e.actor, e.signer_id, e.ip, e.user_agent,
                                   e.sha256_before, e.sha256_after, e.detail)
        WHERE id = e.id
        RETURNING hash INTO prev;
    END LOOP;
END
$$;
-- +goose StatementEnd

ALTER TABLE sign_events ALTER COLUMN seq SET NOT NULL;
ALTER TABLE sign_events ADD CONSTRAINT sign_events_seq UNIQUE (request_id, seq);

-- +goose Down
ALTER TABLE sign_events DROP CONSTRAINT sign_events_seq;
ALTER TABLE sign_events DROP COLUMN seq, DROP COLUMN prev_hash, DROP COLUMN hash;
DROP FUNCTION sign_event_hash;
DROP TABLE sign_codes;
ALTER TABLE sign_signers DROP COLUMN verify_method, DROP COLUMN verified_at, DROP COLUMN verify_detail,
    DROP COLUMN browser_hash, DROP COLUMN consented_at, DROP COLUMN consent_sha256, DROP COLUMN paper_requested_at;
DROP INDEX sign_requests_finished;
DROP INDEX sign_requests_archive_due;
ALTER TABLE sign_requests DROP COLUMN archive, DROP COLUMN record, DROP COLUMN record_sha256, DROP COLUMN trail_head,
    DROP COLUMN archive_due, DROP COLUMN legal_hold;
DROP TABLE sign_disclosures;
DROP TABLE signing_settings;

-- +goose Up
-- Signing (internal/signing): people's own signatures, Hearth's signing
-- certificate authority and the certificates it issues, and signing
-- requests with their signers, fields and audit trail.

-- Hearth's own certificate authority for document signing: made once, on
-- first use. Its key is sealed with the master key (internal/secretbox).
-- crl_number counts the revocation lists it has issued.
CREATE TABLE signing_ca (
    id          boolean PRIMARY KEY DEFAULT true CHECK (id),
    cert_der    bytea NOT NULL,
    key_sealed  bytea NOT NULL,
    crl_number  bigint NOT NULL DEFAULT 0,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- Certificates the authority issued. kind: personal (a person's own, on
-- request, used when they sign), signer (made for one signer of one
-- request) or seal (Hearth's own, for completion certificates). The key
-- is sealed. A revoked certificate is listed in every later CRL.
CREATE TABLE signing_certs (
    id          bigserial PRIMARY KEY,
    kind        text NOT NULL CHECK (kind IN ('personal', 'signer', 'seal')),
    user_id     bigint REFERENCES users (id) ON DELETE SET NULL,
    email       text NOT NULL DEFAULT '',
    serial      text NOT NULL UNIQUE,
    cert_der    bytea NOT NULL,
    key_sealed  bytea NOT NULL,
    not_after   timestamptz NOT NULL,
    revoked_at  timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX signing_certs_user ON signing_certs (user_id) WHERE revoked_at IS NULL;

-- A person's own signatures and initials, as PNG pictures (drawn, typed
-- in a script face, or an uploaded image with its background removed).
CREATE TABLE signature_marks (
    id          bigserial PRIMARY KEY,
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role        text NOT NULL CHECK (role IN ('signature', 'initials')),
    source      text NOT NULL CHECK (source IN ('drawn', 'typed', 'image')),
    png         bytea NOT NULL,
    is_default  boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX signature_marks_user ON signature_marks (user_id, role);

-- A signing request: a document sent to signers. The document being
-- signed lives here (doc) between signatures, each signature an
-- incremental update of it; original_sha256 is the file as sent.
-- status: draft (fields being placed), active, completed, declined,
-- cancelled, expired.
CREATE TABLE sign_requests (
    id               bigserial PRIMARY KEY,
    owner_id         bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    file_id          bigint NOT NULL,
    folder           text NOT NULL,
    name             text NOT NULL,
    message          text NOT NULL DEFAULT '',
    ordered          boolean NOT NULL DEFAULT true,
    status           text NOT NULL DEFAULT 'draft'
                     CHECK (status IN ('draft', 'active', 'completed', 'declined', 'cancelled', 'expired')),
    doc              bytea NOT NULL,
    doc_sha256       text NOT NULL,
    original_sha256  text NOT NULL,
    -- The certificates the signatures use (signers' chains, the timestamp
    -- authority's), DER, for the long-term validation data at completion.
    evidence_certs   bytea[] NOT NULL DEFAULT '{}',
    expires_at       timestamptz,
    remind_days      integer NOT NULL DEFAULT 0 CHECK (remind_days BETWEEN 0 AND 60),
    result_path      text NOT NULL DEFAULT '',
    certificate_path text NOT NULL DEFAULT '',
    created_at       timestamptz NOT NULL DEFAULT now(),
    sent_at          timestamptz,
    finished_at      timestamptz
);
CREATE INDEX sign_requests_owner ON sign_requests (owner_id, created_at DESC);

-- A signer: a Hearth person (user_id) or anyone with an email address.
-- token_hash is the SHA-256 of the link's secret. status: waiting (not
-- their turn yet), pending (may sign now), signed, declined.
CREATE TABLE sign_signers (
    id               bigserial PRIMARY KEY,
    request_id       bigint NOT NULL REFERENCES sign_requests (id) ON DELETE CASCADE,
    position         integer NOT NULL,
    user_id          bigint REFERENCES users (id) ON DELETE SET NULL,
    name             text NOT NULL,
    email            text NOT NULL,
    token_hash       bytea NOT NULL UNIQUE,
    status           text NOT NULL DEFAULT 'waiting' CHECK (status IN ('waiting', 'pending', 'signed', 'declined')),
    declined_reason  text NOT NULL DEFAULT '',
    signed_at        timestamptz,
    last_reminded_at timestamptz,
    UNIQUE (request_id, position)
);
CREATE INDEX sign_signers_user ON sign_signers (user_id) WHERE user_id IS NOT NULL;

-- A field one signer fills in, placed on a page in PDF user space
-- (points, origin bottom-left). kind: signature, initials, date, name,
-- text. value is what the signer entered (text fields).
CREATE TABLE sign_fields (
    id          bigserial PRIMARY KEY,
    request_id  bigint NOT NULL REFERENCES sign_requests (id) ON DELETE CASCADE,
    signer_id   bigint NOT NULL REFERENCES sign_signers (id) ON DELETE CASCADE,
    kind        text NOT NULL CHECK (kind IN ('signature', 'initials', 'date', 'name', 'text')),
    page        integer NOT NULL CHECK (page >= 1),
    x           double precision NOT NULL,
    y           double precision NOT NULL,
    w           double precision NOT NULL CHECK (w > 0),
    h           double precision NOT NULL CHECK (h > 0),
    label       text NOT NULL DEFAULT '',
    value       text NOT NULL DEFAULT ''
);
CREATE INDEX sign_fields_request ON sign_fields (request_id);

-- The audit trail: every event of a request, in order, never changed.
-- sha256_before/after: the document's hash around a change.
CREATE TABLE sign_events (
    id             bigserial PRIMARY KEY,
    request_id     bigint NOT NULL REFERENCES sign_requests (id) ON DELETE CASCADE,
    signer_id      bigint REFERENCES sign_signers (id) ON DELETE SET NULL,
    at             timestamptz NOT NULL DEFAULT now(),
    kind           text NOT NULL,
    actor          text NOT NULL,
    ip             text NOT NULL DEFAULT '',
    user_agent     text NOT NULL DEFAULT '',
    sha256_before  text NOT NULL DEFAULT '',
    sha256_after   text NOT NULL DEFAULT '',
    detail         text NOT NULL DEFAULT ''
);
CREATE INDEX sign_events_request ON sign_events (request_id, id);

-- +goose Down
DROP TABLE sign_events;
DROP TABLE sign_fields;
DROP TABLE sign_signers;
DROP TABLE sign_requests;
DROP TABLE signature_marks;
DROP TABLE signing_certs;
DROP TABLE signing_ca;

-- +goose Up
-- A signing request being prepared and not sent (internal/signing
-- drafts.go): the request screen's state as its owner left it, saved as
-- they work so they can come back to it. Kept apart from sign_requests on
-- purpose: a draft has no signer rows and so no links, tokens, inbox
-- entries or mail; nobody but its owner can reach it. body is the
-- screen's state (signers as typed, placed fields, order, message),
-- checked for shape by the API; name is the document's name when last
-- saved, for the list.
CREATE TABLE sign_drafts (
    id          bigserial PRIMARY KEY,
    owner_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    file_id     bigint NOT NULL,
    name        text NOT NULL,
    body        jsonb NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sign_drafts_owner ON sign_drafts (owner_id, updated_at DESC);

-- +goose Down
DROP TABLE sign_drafts;

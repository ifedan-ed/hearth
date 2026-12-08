-- +goose Up
-- A signer not known yet when a request is sent (internal/signing
-- placeholders.go): a placeholder with a label for a name, no address and
-- status 'unassigned', whose fields go into the document with everyone
-- else's. The sender later names the person (the row becomes theirs) or
-- removes it. The previous release never writes 'unassigned', so the
-- wider check changes nothing for it; added NOT VALID and validated
-- after, so the table is not held for a scan under the strong lock.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sign_signers DROP CONSTRAINT sign_signers_status_check;
-- previous-release-safe: widened CHECK (adds 'unassigned', which the previous release never writes)
ALTER TABLE sign_signers ADD CONSTRAINT sign_signers_status_check
    CHECK (status IN ('waiting', 'pending', 'signed', 'declined', 'unassigned')) NOT VALID;
ALTER TABLE sign_signers VALIDATE CONSTRAINT sign_signers_status_check;

-- +goose Down
DELETE FROM sign_signers WHERE status = 'unassigned';
ALTER TABLE sign_signers DROP CONSTRAINT sign_signers_status_check;
ALTER TABLE sign_signers ADD CONSTRAINT sign_signers_status_check
    CHECK (status IN ('waiting', 'pending', 'signed', 'declined'));

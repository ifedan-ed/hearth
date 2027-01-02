-- +goose Up
-- The public keys an end-to-end folder's metadata was signed with, kept
-- beside it: the signer may make new keys or have their account deleted,
-- and the folder's other members still have to check what was signed.
-- Empty where a release before this one wrote the row, or the signer's keys
-- were already gone: a member then asks for the signer's present keys, as
-- before. A bundle is used only when it hashes to the envelope's signer.
SET LOCAL lock_timeout = '5s';
ALTER TABLE crypt_metadata ADD COLUMN signer_public bytea;

-- Who stored a row signed it. Their keys go in when the envelope names
-- their fingerprint (64 hex digits, found as bytes: an envelope's other
-- fields are base64).
UPDATE crypt_metadata m SET signer_public = i.public_bundle
FROM crypt_identities i
WHERE i.user_id = m.updated_by AND position(convert_to(i.fingerprint, 'UTF8') IN m.envelope) > 0;

-- +goose Down
ALTER TABLE crypt_metadata DROP COLUMN signer_public;

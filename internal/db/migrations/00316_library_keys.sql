-- +goose Up
-- Files moved from an encrypted folder into a space's library stayed
-- sealed under the key of the account they came from: the conversion did
-- not know the libraries. This queues one look at every stored file, which
-- opens them (files.SettleKeys); it runs in the background and goes on
-- after a restart. Only where a person or a team folder has a key: nothing
-- else can have been moved sealed.
SET LOCAL lock_timeout = '5s';
INSERT INTO jobs (kind, key, payload, run_at, max_attempts)
SELECT 'files.crypt_keys', 'owner:', '{}', now(), 50
WHERE EXISTS (SELECT 1 FROM crypt_keys WHERE owner <> 'uploads')
ON CONFLICT (kind, key) WHERE state IN ('pending', 'running') AND key IS NOT NULL DO NOTHING;

-- +goose Down
DELETE FROM jobs WHERE kind = 'files.crypt_keys';

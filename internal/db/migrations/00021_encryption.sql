-- +goose Up
-- File encryption (phase 4a; decisions.md, "file encryption"; formats in
-- docs/encryption.md).

-- Owner keys of the at-rest level: one current key per account ("home:5")
-- and team folder ("tf:3"), sealed with a key derived from Hearth's
-- master key. Retired keys stay so older files keep opening.
CREATE TABLE crypt_keys (
    id         bytea PRIMARY KEY CHECK (length(id) = 16),
    owner      text NOT NULL,
    sealed     bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    retired_at timestamptz
);
CREATE UNIQUE INDEX crypt_keys_current ON crypt_keys (owner) WHERE retired_at IS NULL;

-- Folders (or a whole account: its root entry) that are encrypted. The row
-- hangs on the folder's entry, so it moves with the folder and goes with
-- it. state: 'on'; 'encrypting' or 'decrypting' while the files already
-- there are converted (done of total).
CREATE TABLE crypt_folders (
    entry_id bigint PRIMARY KEY REFERENCES fs_entries (id) ON DELETE CASCADE,
    mode     text NOT NULL CHECK (mode IN ('rest', 'e2ee')),
    state    text NOT NULL CHECK (state IN ('on', 'encrypting', 'decrypting')),
    set_by   bigint REFERENCES users (id) ON DELETE SET NULL,
    set_at   timestamptz NOT NULL DEFAULT now(),
    done     bigint NOT NULL DEFAULT 0,
    total    bigint NOT NULL DEFAULT 0
);

-- End to end: each person's keys. The server holds the public bundle and
-- the private bundle sealed by the account key, which only the passphrase
-- or the recovery key (neither ever sent here) unwraps.
CREATE TABLE crypt_identities (
    user_id        bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    public_bundle  bytea NOT NULL,
    fingerprint    text NOT NULL,
    sealed_private bytea NOT NULL,
    pass_wrap      bytea NOT NULL,
    recovery_wrap  bytea NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- End to end: each folder's signed, encrypted metadata. counter only grows
-- by one per write, so two writers never overwrite each other unseen.
CREATE TABLE crypt_metadata (
    entry_id   bigint PRIMARY KEY REFERENCES fs_entries (id) ON DELETE CASCADE,
    counter    bigint NOT NULL,
    envelope   bytea NOT NULL,
    updated_by bigint REFERENCES users (id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE crypt_metadata;
DROP TABLE crypt_identities;
DROP TABLE crypt_folders;
DROP TABLE crypt_keys;

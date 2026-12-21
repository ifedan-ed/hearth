-- +goose Up
-- Remember each successful first connection even after its credentials
-- are removed. A second pending sign-in must not undo the disconnect.
CREATE TABLE conference_connection_versions (
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    provider text NOT NULL CHECK (provider IN ('google_meet', 'zoom', 'teams')),
    generation bigint NOT NULL DEFAULT 1 CHECK (generation > 0),
    PRIMARY KEY (user_id, provider)
);

-- A meeting retains the opaque connection ID it was scheduled with. Removing
-- a grant and signing in again must never give old meetings to a new host.
CREATE TABLE conference_connections (
    id text PRIMARY KEY CHECK (octet_length(id) = 43),
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    provider text NOT NULL CHECK (provider IN ('google_meet', 'zoom', 'teams')),
    registration text NOT NULL CHECK (octet_length(registration) = 43),
    host_id text NOT NULL CHECK (octet_length(host_id) BETWEEN 1 AND 255),
    org_id text NOT NULL CHECK (octet_length(org_id) <= 255),
    email text NOT NULL CHECK (octet_length(email) <= 320),
    generation bigint NOT NULL DEFAULT 1 CHECK (generation > 0),
    status text NOT NULL CHECK (status IN ('ready', 'refreshing', 'checking', 'reconnect')),
    access_sealed bytea,
    refresh_sealed bytea,
    expires_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, provider),
    CHECK ((provider = 'google_meet') = (org_id = '')),
    CHECK ((status = 'reconnect') = (access_sealed IS NULL)),
    CHECK ((status = 'reconnect') = (refresh_sealed IS NULL))
);

-- +goose Down
DROP TABLE conference_connections;
DROP TABLE conference_connection_versions;

-- +goose Up
-- The other Hearth servers an administrator connected (Administration,
-- Security, Connected servers; internal/ocm servers.go): people on two
-- servers that list each other are found by name in Share with. And where
-- a share from another server is read, when the offer says. Expand only: a
-- new table, which the previous release never reads or writes, and a
-- column it leaves at its default.
CREATE TABLE connected_servers (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- https://cloud.example.org: as the other server names itself, in
    -- lower case, with no slash at the end.
    address    text NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- The address in the offer (protocol.webdav.uri); empty for servers of the
-- protocol's first version, whose shares are all read at one place.
ALTER TABLE remote_shares ADD COLUMN uri text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE remote_shares DROP COLUMN uri;
DROP TABLE connected_servers;

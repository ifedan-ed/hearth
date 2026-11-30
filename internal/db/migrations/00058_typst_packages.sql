-- +goose Up
-- Hearth's mirror of Typst Universe (internal/typstpkg; docs/typst-v2.md,
-- step 3): one row per package version mirrored, with the SHA-256 its
-- archive had when first fetched (the registry publishes none); a
-- version is never fetched again or replaced while its row is here.
CREATE TABLE typst_packages (
    namespace  text NOT NULL,
    name       text NOT NULL,
    version    text NOT NULL,
    sha256     bytea NOT NULL,
    size       bigint NOT NULL,
    unpacked   bigint NOT NULL,
    fetched_at timestamptz NOT NULL DEFAULT now(),
    used_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (namespace, name, version)
);

-- +goose Down
DROP TABLE typst_packages;

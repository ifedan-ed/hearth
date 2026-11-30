-- +goose Up
-- Co-editing of Typst documents (internal/typstlive; docs/typst-v2.md,
-- step 4): one live session per .typ file being edited, holding the
-- text after every change, and the numbered changes of the session's
-- epoch (editors that fall behind fetch them). The file stays the truth:
-- the server writes it, and a session ends when nobody has the file open
-- and it is written. file_id has no foreign key, as typst_bibliographies
-- (the files core keeps one lock order for fs_entries).
CREATE TABLE typst_live (
    file_id    bigint PRIMARY KEY,
    epoch      text NOT NULL,
    version    bigint NOT NULL DEFAULT 0,
    text       text NOT NULL,
    -- What the file held when last read or written, and its etag: an
    -- outside edit is found by the etag and merged against this text.
    base_text  text NOT NULL,
    base_etag  text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    written_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE typst_live_updates (
    file_id   bigint NOT NULL REFERENCES typst_live (file_id) ON DELETE CASCADE,
    version   bigint NOT NULL,
    client_id text NOT NULL,
    changes   jsonb NOT NULL,
    PRIMARY KEY (file_id, version)
);

-- +goose Down
DROP TABLE typst_live_updates;
DROP TABLE typst_live;

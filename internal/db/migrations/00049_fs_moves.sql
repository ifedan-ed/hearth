-- +goose Up
-- A rename on a storage backend that is being recorded: a move, a delete
-- into the trash or a restore from it (internal/files moves.go). The row
-- is committed before the bytes are renamed and deleted by the
-- transaction that moves the entries' rows, so a row is left exactly when
-- a process died between the two (or could not put the bytes back after
-- a failure). Whoever finds one renames the bytes back, and until then a
-- listing does not take the old place for deleted.
--
-- (from_key, from_path) and (to_key, to_path) are places as the entries'
-- rows name them: a storage key and the path in it; key '' is the primary
-- store itself (the trash's folder). trash_item is the trash item made
-- for a delete, which goes when the delete is undone.
CREATE TABLE fs_moves (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    from_key   text NOT NULL,
    from_path  text NOT NULL,
    to_key     text NOT NULL,
    to_path    text NOT NULL,
    trash_item bigint,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE fs_moves;

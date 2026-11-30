-- +goose Up
-- The Nextcloud importer's ledger (internal/ncimport): one row per thing
-- it copied into an account, so a second run updates what changed in
-- Nextcloud, copies nothing twice and never touches what it did not make.
--
-- source is the Nextcloud instance and account ("https://cloud.example.org
-- alice"); kind is what the row is (calendar, event, addressbook, contact,
-- subscription, notebook, note, folder, file); source_id is its name there
-- (a collection's address, an object's address in its collection, a note's
-- id, a file's path). source_tag is what Nextcloud said of it when it was
-- copied (its etag, and for files size and time too), so an unchanged item
-- is not read again. target is the Hearth object made (a collection id, an
-- object's address, a page id, a path); target_tag is Hearth's etag right
-- after the copy, so a copy changed in Hearth since is seen and kept.
-- An empty target_tag marks a copy begun and not finished (an interrupted
-- run): the next run finishes it.
CREATE TABLE ncimport_items (
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    source     text NOT NULL CHECK (length(source) BETWEEN 1 AND 2000),
    kind       text NOT NULL CHECK (kind IN ('calendar', 'event', 'subscription', 'addressbook', 'contact',
                                             'notebook', 'note', 'folder', 'file')),
    source_id  text NOT NULL CHECK (length(source_id) BETWEEN 1 AND 8000),
    source_tag text NOT NULL,
    target     text NOT NULL,
    target_tag text NOT NULL,
    copied_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, source, kind, source_id)
);

-- +goose Down
DROP TABLE ncimport_items;

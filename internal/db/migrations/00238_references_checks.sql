-- +goose Up
-- References: every record checked against its official record
-- (Crossref or DataCite for a DOI, PubMed for a PMID, arXiv, Open Library
-- for a book's ISBN), and a DOI looked for by title (OpenAlex) for a
-- record with no identifier (internal/references, check.go;
-- decisions.md, "References: records checked at their sources").
--
-- check_state: pending (not checked yet: every record stored before
-- this release, which the background pass then checks), verified (the
-- source's title agrees), mismatch (the identifier names another paper),
-- not_found (the source does not know it), unreachable (the source could
-- not be asked; asked again after check_after), no_id (no identifier,
-- none found by title), found (no identifier given, a DOI found by title
-- and attached).
-- check_source: the source asked ("Crossref", "PubMed", ...).
-- check_fill: when the check succeeds, the source's record replaces the
-- one stored (a record added while its source was down, or after an
-- import's time for checks ran out). Off for records stored before this
-- release and for records a person has edited: their data stands.
-- previous-release-safe: new columns with defaults; the CHECK is on a column the previous release never writes
ALTER TABLE ref_items
    ADD COLUMN check_state text NOT NULL DEFAULT 'pending'
        CHECK (check_state IN ('pending', 'verified', 'mismatch', 'not_found', 'unreachable', 'no_id', 'found')),
    ADD COLUMN check_source text NOT NULL DEFAULT '',
    ADD COLUMN check_fill boolean NOT NULL DEFAULT false,
    ADD COLUMN check_tries integer NOT NULL DEFAULT 0,
    ADD COLUMN check_after timestamptz,
    ADD COLUMN checked_at timestamptz;

-- The background pass's queue: the records still to check, small once
-- the first pass is done.
CREATE INDEX ref_items_check_due ON ref_items (id)
    WHERE check_state IN ('pending', 'unreachable') AND deleted_at IS NULL;

-- +goose Down
DROP INDEX ref_items_check_due;
ALTER TABLE ref_items DROP COLUMN check_state, DROP COLUMN check_source, DROP COLUMN check_fill,
    DROP COLUMN check_tries, DROP COLUMN check_after, DROP COLUMN checked_at;

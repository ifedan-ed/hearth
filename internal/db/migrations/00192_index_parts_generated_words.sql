-- +goose Up
-- index_parts.tsv (a part's words, for the word search) becomes a column
-- Postgres computes from the part's heading and body, instead of one the
-- insert statement fills with the same expression.
--
-- Why: the words are derived, and they were more than half of what a copy
-- of the table carries (90 MB of 154 MB on live). A generated column is
-- left out of every dump and computed again on load (pg_dump, and
-- Hearth's own backup, internal/backup/dbcopy), so the dump taken before
-- each deploy and the nightly backup stop writing them: copying the table
-- out took 10.7 s per dump on live and takes a fraction of that without
-- them (docs/performance.md, "The database, second pass"). It also
-- cannot drift from the text: there is one expression, here.
--
-- Postgres has no way to turn a filled column into a generated one in
-- place, so the column is dropped and added again: the table is written
-- again once and its word index built again, under a lock that makes
-- searches and the indexing lane wait (measured at live's size and ten
-- times it in performance.md). The index's settings are those of
-- migrations 47 and 52: 1000 statistics entries (the word finder reads
-- the common words from them) and no pending list.
--
-- breaks-previous-release: the previous release's AddIndexParts writes tsv itself, which Postgres refuses for a generated column, so its indexing lane cannot store new texts on this schema (searching and reading work); a filled column cannot be made generated in an expand step and a contract step without writing the whole table twice
-- A Compose deploy stops the previous release before this runs; a
-- rollback past this migration needs the dump taken before it (or the
-- Down section).
ALTER TABLE index_parts DROP COLUMN tsv;
ALTER TABLE index_parts ADD COLUMN tsv tsvector NOT NULL GENERATED ALWAYS AS (
    setweight(to_tsvector('english'::regconfig, heading), 'B') ||
    setweight(to_tsvector('english'::regconfig, body), 'D')) STORED;
ALTER TABLE index_parts ALTER COLUMN tsv SET STATISTICS 1000;
CREATE INDEX index_parts_tsv ON index_parts USING gin (tsv) WITH (fastupdate = off);
-- The planner and the word finder (internal/index terms.go) read the
-- column's statistics, which went with the old column.
ANALYZE index_parts;

-- +goose Down
ALTER TABLE index_parts DROP COLUMN tsv;
ALTER TABLE index_parts ADD COLUMN tsv tsvector;
UPDATE index_parts SET tsv = setweight(to_tsvector('english', heading), 'B') || setweight(to_tsvector('english', body), 'D');
ALTER TABLE index_parts ALTER COLUMN tsv SET NOT NULL;
ALTER TABLE index_parts ALTER COLUMN tsv SET STATISTICS 1000;
CREATE INDEX index_parts_tsv ON index_parts USING gin (tsv) WITH (fastupdate = off);
ANALYZE index_parts;

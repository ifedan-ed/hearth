-- +goose Up
-- The meaning finder's cutoff (internal/index, docs/copilot-v2.md "The
-- meaning cutoff"): the least cosine similarity a part must have to the
-- query to be found by meaning. An embedding has no "no match", so
-- without it a query about nothing held returns the nearest documents
-- anyway. It belongs to the embedding model (each model's scores sit in
-- their own range) and is set with it: the admin screen fills in the
-- value calibrated on the evaluation for a model Hearth has measured.
-- 0 keeps every part (no model chosen, or none calibrated yet).
ALTER TABLE index_settings
    ADD COLUMN embed_min_score real NOT NULL DEFAULT 0 CHECK (embed_min_score >= 0 AND embed_min_score < 1);

-- The word index without a pending list (docs/performance.md, "Words
-- after a bulk load"). With Postgres's default (fastupdate on) new parts
-- wait in a list every word search reads whole until autovacuum folds
-- them in: after a backfill or an import a word search took about 400 ms
-- instead of 30. Without it each part goes straight into the index:
-- writing a document's parts takes about 23 ms instead of 11 (the
-- indexing lane's work, never a person's save), and searches stay at
-- their steady speed. What is pending now is folded in once.
ALTER INDEX index_parts_tsv SET (fastupdate = off);
SELECT gin_clean_pending_list('index_parts_tsv');

-- +goose Down
ALTER INDEX index_parts_tsv RESET (fastupdate);
ALTER TABLE index_settings DROP COLUMN embed_min_score;

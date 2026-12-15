-- +goose Up
-- References: records looked up at Crossref before its type names were
-- mapped to CSL's were stored as "document" (Crossref sends
-- "journal-article"; decisions.md, "References: records checked at their
-- sources"), so a journal article cited as a document. The ones still as
-- Crossref gave them (its "source" variable, never edited since they
-- were added, not in the trash) are checked again with check_fill on:
-- the background pass (references.check) asks Crossref, and when the
-- titles agree stores Crossref's record over the stored one, which is
-- the same data with the type now mapped, and logs each record it
-- fills. A record a person typed or edited is not touched.
UPDATE ref_items SET check_state = 'pending', check_source = '', check_fill = true, check_tries = 0,
    check_after = NULL, checked_at = NULL
WHERE type = 'document' AND doi IS NOT NULL AND csl->>'source' = 'Crossref'
    AND updated_at = created_at AND deleted_at IS NULL;

-- +goose Down
-- Nothing to undo: the records are only marked to be checked again.
SELECT 1;

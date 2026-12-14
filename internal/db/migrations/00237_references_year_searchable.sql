-- +goose Up
-- The Citations panel's quick search looks in titles, creators and years
-- only (Zotero's "Title, Creator, Year"), as a filter on the search
-- vector's weights A (titles) and B (people and identifiers). The year
-- joins B from this release (references/derive.go); the records already
-- stored get it here. Derived data only: the records themselves are not
-- touched, and a later edit of a record writes the same vector.
UPDATE ref_items SET search = search || setweight(to_tsvector('english', year::text), 'B')
WHERE year IS NOT NULL;

-- +goose Down
-- The year in the vector does no harm to an older release (it searched
-- every weight already), so it stays.
SELECT 1;

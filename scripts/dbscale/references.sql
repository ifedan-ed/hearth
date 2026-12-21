-- On a test database only, after scripts/dbscale/fill.sql. The first
-- account gets a 10,000-record library, the other 199 get 50 each.
-- Every 400th title matches "kawaaa". A tenth of the papers are unfiled.
BEGIN;
INSERT INTO ref_libraries (owner_id, uid)
SELECT u.id, lpad(u.id::text, 12, '0') FROM users u ORDER BY u.id;

INSERT INTO ref_collections (library_id, name)
SELECT l.id, 'Project ' || g
FROM ref_libraries l CROSS JOIN generate_series(1, 10) g WHERE l.owner_id = 1;

INSERT INTO ref_collections (library_id, parent_id, name)
SELECT c.library_id, c.id, c.name || ' part ' || g
FROM ref_collections c CROSS JOIN generate_series(1, 5) g;

WITH papers AS (
    SELECT l.id AS library_id, g, 'Heart disease study ' || g ||
           CASE WHEN g % 400 = 0 THEN ' kawaaa' ELSE '' END AS title,
           '10.1000/bench.' || g AS doi, (30000000 + g)::text AS pmid
    FROM ref_libraries l
    CROSS JOIN LATERAL generate_series(1, CASE WHEN l.owner_id = 1 THEN 10000 ELSE 50 END) g
)
INSERT INTO ref_items (library_id, key, csl, type, title, authors, year, container, doi, pmid, search)
SELECT library_id, translate(upper(lpad(to_hex(g), 8, '0')), '01', 'GH'),
       jsonb_build_object('type', 'article-journal', 'title', title, 'abstract', repeat('Outcomes of repair in children. ', 40)),
       'article-journal', title, 'Morgan N, Garcia E', 2022, 'Journal of medicine', doi, pmid,
       setweight(to_tsvector('english', title), 'A') ||
       setweight(to_tsvector('english', 'Morgan Garcia 2022 ' || doi || ' ' || pmid), 'B') ||
       setweight(to_tsvector('english', 'Journal of medicine. Outcomes of repair in children.'), 'C')
FROM papers ORDER BY library_id, g;

WITH children AS (
    SELECT id, library_id, row_number() OVER (ORDER BY id) - 1 AS n
    FROM ref_collections WHERE parent_id IS NOT NULL
)
INSERT INTO ref_item_collections (item_id, collection_id)
SELECT i.id, c.id FROM ref_items i JOIN children c ON c.library_id = i.library_id AND i.id % 50 = c.n
WHERE i.id % 10 <> 0;
COMMIT;
ANALYZE ref_libraries;
ANALYZE ref_items;
ANALYZE ref_collections;
ANALYZE ref_item_collections;

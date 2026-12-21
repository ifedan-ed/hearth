-- RefPageSearch, a 25-record search in the heavy library (load references.sql).
WITH words_in AS MATERIALIZED (SELECT websearch_to_tsquery('english', 'kawaaa') AS words),
eligible AS NOT MATERIALIZED (
    SELECT i.id, i.created_at, i.search, i.doi, i.pmid
    FROM ref_items i
    WHERE i.library_id = (SELECT id FROM ref_libraries WHERE owner_id = 1) AND i.deleted_at IS NULL
), matches AS (
    SELECT e.id, e.created_at FROM eligible e
    WHERE e.search @@ (SELECT words FROM words_in)
      AND (NOT false OR ts_filter(e.search, '{a,b}') @@ (SELECT words FROM words_in))
    UNION
    SELECT e.id, e.created_at FROM eligible e WHERE e.doi IS NOT NULL AND e.doi = lower('kawaaa')
    UNION
    SELECT e.id, e.created_at FROM eligible e WHERE e.pmid IS NOT NULL AND e.pmid = 'kawaaa'
)
SELECT tally.total, coalesce(i.id, 0)::bigint AS id, coalesce(i.title, '')::text AS title,
       coalesce(i.authors, '')::text AS authors, coalesce(i.year, 0)::int AS year,
       coalesce(i.container, '')::text AS container, coalesce(i.doi, '')::text AS doi, coalesce(i.pmid, '')::text AS pmid
FROM (SELECT count(*)::bigint AS total FROM matches) tally
LEFT JOIN (SELECT m.id FROM matches m ORDER BY m.created_at DESC, m.id DESC
           LIMIT 50 OFFSET 0) page ON true
LEFT JOIN ref_items i ON i.id = page.id
ORDER BY i.created_at DESC, i.id DESC;

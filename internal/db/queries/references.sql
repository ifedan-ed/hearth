-- References (internal/references): libraries, collections, records,
-- notes and linked files.

-- Libraries -------------------------------------------------------------

-- Serialize additions to the same library until commit. A library list
-- upserts its personal library row, so leave that row free for readers.
-- name: RefLockAdds :exec
SELECT pg_advisory_xact_lock(hashtextextended('ref-add', sqlc.arg(library_id)::bigint));

-- name: RefPersonalLibrary :one
INSERT INTO ref_libraries (owner_id, uid) VALUES ($1, $2)
ON CONFLICT (owner_id) DO UPDATE SET owner_id = excluded.owner_id
RETURNING id, uid;

-- name: RefEnsureTeamLibraries :exec
-- Every team the person is in gets its library (made on first sight).
INSERT INTO ref_libraries (team_id, uid)
SELECT m.team_id, substr(md5(random()::text || m.team_id::text), 1, 12)
FROM team_members m WHERE m.user_id = $1
ON CONFLICT (team_id) DO NOTHING;

-- name: RefLibrariesOf :many
-- The person's own library and their teams', with their role and the
-- number of records (not in the trash).
SELECT l.id, l.uid, l.owner_id, l.team_id, coalesce(t.name, '')::text AS team_name,
       coalesce(m.role, 'owner')::text AS role,
       (SELECT count(*) FROM ref_items i WHERE i.library_id = l.id AND i.deleted_at IS NULL)::bigint AS items
FROM ref_libraries l
LEFT JOIN teams t ON t.id = l.team_id
LEFT JOIN team_members m ON m.team_id = l.team_id AND m.user_id = sqlc.arg(user_id)::bigint
WHERE l.owner_id = sqlc.arg(user_id)::bigint OR m.user_id IS NOT NULL
ORDER BY l.owner_id IS NULL, t.name;

-- name: RefReadableLibraries :many
-- A search needs the person's standing, not a count of all their records.
SELECT l.id, 'owner'::text AS role FROM ref_libraries l WHERE l.owner_id = sqlc.arg(user_id)::bigint
UNION ALL
SELECT l.id, m.role::text AS role
FROM team_members m JOIN ref_libraries l ON l.team_id = m.team_id
WHERE m.user_id = sqlc.arg(user_id)::bigint;

-- name: RefLibraryAccess :one
-- The person's standing in a library: "owner" for their own, else their
-- role in its team; no row when they have none.
SELECT l.id, l.uid, l.team_id,
       CASE WHEN l.owner_id = sqlc.arg(user_id)::bigint THEN 'owner' ELSE m.role END::text AS role
FROM ref_libraries l
LEFT JOIN team_members m ON m.team_id = l.team_id AND m.user_id = sqlc.arg(user_id)::bigint
WHERE l.id = sqlc.arg(library_id)::bigint AND (l.owner_id = sqlc.arg(user_id)::bigint OR m.user_id IS NOT NULL);

-- name: RefItemLibrary :one
SELECT library_id, (deleted_at IS NOT NULL)::boolean AS deleted FROM ref_items WHERE id = $1;

-- name: RefCollectionLibrary :one
SELECT library_id FROM ref_collections WHERE id = $1;

-- name: RefNoteLibrary :one
SELECT library_id FROM ref_notes WHERE id = $1;

-- name: RefFileLibrary :one
SELECT i.library_id FROM ref_files f JOIN ref_items i ON i.id = f.item_id WHERE f.id = $1;

-- Collections -------------------------------------------------------------

-- name: RefCollections :many
-- A library screen asks for one library, a document's tree for all the
-- readable ones. Count direct members only, ignoring trashed records.
SELECT c.library_id, c.id, c.parent_id, c.name, count(i.id)::bigint AS items
FROM ref_collections c
LEFT JOIN ref_item_collections ic ON ic.collection_id = c.id
LEFT JOIN ref_items i ON i.id = ic.item_id AND i.deleted_at IS NULL
WHERE c.library_id = ANY(sqlc.arg(libraries)::bigint[])
GROUP BY c.library_id, c.id
ORDER BY c.library_id, lower(c.name), c.id;

-- name: RefCreateCollection :one
INSERT INTO ref_collections (library_id, parent_id, name) VALUES ($1, $2, $3) RETURNING id;

-- name: RefUpdateCollection :exec
UPDATE ref_collections SET name = $2, parent_id = $3 WHERE id = $1;

-- name: RefDeleteCollection :exec
DELETE FROM ref_collections WHERE id = $1;

-- name: RefCollectionByName :one
SELECT id FROM ref_collections
WHERE library_id = $1 AND parent_id IS NOT DISTINCT FROM sqlc.narg(parent_id)::bigint AND name = $2
ORDER BY id LIMIT 1;

-- name: RefCollectionAncestors :many
-- The collection and those above it (moving one under itself is refused).
-- UNION: each once, so two stored inside each other end it.
WITH RECURSIVE up(id, parent_id) AS (
    SELECT c.id, c.parent_id FROM ref_collections c WHERE c.id = $1
    UNION
    SELECT c.id, c.parent_id FROM ref_collections c JOIN up ON c.id = up.parent_id
)
SELECT id FROM up;

-- name: RefCollectionTrees :many
-- The collections of a library given and every one under them, each once.
WITH RECURSIVE down(id) AS (
    SELECT c.id FROM ref_collections c WHERE c.id = ANY(sqlc.arg(ids)::bigint[]) AND c.library_id = sqlc.arg(library_id)::bigint
    UNION
    SELECT c.id FROM ref_collections c JOIN down ON c.parent_id = down.id
)
SELECT id FROM down;

-- name: RefItemsInCollections :many
-- The ids of the records in any of the collections (each once).
SELECT DISTINCT ic.item_id FROM ref_item_collections ic WHERE ic.collection_id = ANY(sqlc.arg(ids)::bigint[]);

-- Records -------------------------------------------------------------

-- name: RefInsertItem :batchone
-- Sent in batches: an import of 10,000 records is one round trip per
-- batch, not per record.
-- The check columns say how the record was checked at its source as it
-- came in (references/check.go); checked_at is set when it was.
INSERT INTO ref_items (library_id, key, csl, extra, tags, type, title, authors, year, container,
    doi, pmid, pmcid, isbn, title_key, first_author, search, created_by,
    check_state, check_source, check_fill, check_after, checked_at)
VALUES (sqlc.arg(library_id), sqlc.arg(key), sqlc.arg(csl), sqlc.arg(extra), sqlc.arg(tags), sqlc.arg(type),
    sqlc.arg(title), sqlc.arg(authors), sqlc.narg(year), sqlc.arg(container), sqlc.narg(doi), sqlc.narg(pmid),
    sqlc.narg(pmcid), sqlc.arg(isbn)::text[], sqlc.arg(title_key), sqlc.arg(first_author),
    setweight(to_tsvector('english', sqlc.arg(w_a)::text), 'A') || setweight(to_tsvector('english', sqlc.arg(w_b)::text), 'B') ||
    setweight(to_tsvector('english', sqlc.arg(w_c)::text), 'C') || setweight(to_tsvector('english', sqlc.arg(w_d)::text), 'D'),
    sqlc.narg(created_by), sqlc.arg(check_state), sqlc.arg(check_source), sqlc.arg(check_fill)::boolean, sqlc.narg(check_after),
    CASE WHEN sqlc.arg(check_state)::text = 'pending' THEN NULL ELSE now() END)
RETURNING id, created_at, updated_at;

-- name: RefUpdateItem :exec
UPDATE ref_items SET csl = sqlc.arg(csl), extra = sqlc.arg(extra), tags = sqlc.arg(tags), type = sqlc.arg(type),
    title = sqlc.arg(title), authors = sqlc.arg(authors), year = sqlc.narg(year), container = sqlc.arg(container),
    doi = sqlc.narg(doi), pmid = sqlc.narg(pmid), pmcid = sqlc.narg(pmcid), isbn = sqlc.arg(isbn)::text[], title_key = sqlc.arg(title_key),
    first_author = sqlc.arg(first_author),
    search = setweight(to_tsvector('english', sqlc.arg(w_a)::text), 'A') || setweight(to_tsvector('english', sqlc.arg(w_b)::text), 'B') ||
        setweight(to_tsvector('english', sqlc.arg(w_c)::text), 'C') || setweight(to_tsvector('english', sqlc.arg(w_d)::text), 'D'),
    updated_at = now()
WHERE id = sqlc.arg(id);

-- name: RefItem :one
SELECT id, library_id, key, csl, extra, tags, created_at, updated_at, deleted_at, check_state, check_source, checked_at
FROM ref_items WHERE id = $1;

-- RefItem, held until the transaction ends, so that two changes at once
-- each start from what the other left.
-- name: LockRefItem :exec
SELECT id FROM ref_items WHERE id = $1 FOR UPDATE;

-- name: LockRefItems :exec
-- Records held until the transaction ends, in one order, so that two
-- changes of many at once wait for each other and never both for ever.
SELECT id FROM ref_items WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND library_id = sqlc.arg(library_id) ORDER BY id FOR UPDATE;

-- name: RefItemsByIDs :many
SELECT id, library_id, key, csl, extra, tags, created_at, updated_at, deleted_at FROM ref_items
WHERE id = ANY(sqlc.arg(ids)::bigint[]);

-- name: RefItemsOfLibrary :many
-- Every record of a library (or its trash) for exporting.
SELECT id, library_id, key, csl, extra, tags, created_at, updated_at, deleted_at FROM ref_items
WHERE library_id = $1 AND deleted_at IS NULL ORDER BY id;

-- The list's rows: what the library screen draws, nothing more (the
-- record itself is read when it is opened). Newest first; the screen
-- sorts on the client. One statement per shape (the library, chosen
-- collections, the unfiled, each with or without words) rather than one
-- with "$x IS NULL OR ..." in front of each filter: a prepared
-- statement's generic plan cannot drop such a branch, and scanned the
-- whole library for a collection of 200 records and matched the words
-- against every row (docs/performance.md, "References: collections and
-- duplicates"). The six return the same columns.

-- name: RefList :many
SELECT i.id, i.key, i.type, i.title, i.authors, i.year, i.container, i.doi, i.pmid, i.tags, i.created_at,
       EXISTS (SELECT 1 FROM ref_files f WHERE f.item_id = i.id)::boolean AS has_file,
       EXISTS (SELECT 1 FROM ref_notes n WHERE n.item_id = i.id)::boolean AS has_note
FROM ref_items i
WHERE i.library_id = sqlc.arg(library_id) AND (i.deleted_at IS NOT NULL) = sqlc.arg(trash)::boolean
ORDER BY i.created_at DESC, i.id DESC;

-- name: RefListIn :many
-- The records in any of the collections (each once).
SELECT i.id, i.key, i.type, i.title, i.authors, i.year, i.container, i.doi, i.pmid, i.tags, i.created_at,
       EXISTS (SELECT 1 FROM ref_files f WHERE f.item_id = i.id)::boolean AS has_file,
       EXISTS (SELECT 1 FROM ref_notes n WHERE n.item_id = i.id)::boolean AS has_note
FROM ref_items i
WHERE i.id IN (SELECT ic.item_id FROM ref_item_collections ic WHERE ic.collection_id = ANY(sqlc.arg(collections)::bigint[]))
  AND i.library_id = sqlc.arg(library_id) AND i.deleted_at IS NULL
ORDER BY i.created_at DESC, i.id DESC;

-- name: RefListUnfiled :many
-- The records in no collection (Zotero's Unfiled Items).
SELECT i.id, i.key, i.type, i.title, i.authors, i.year, i.container, i.doi, i.pmid, i.tags, i.created_at,
       EXISTS (SELECT 1 FROM ref_files f WHERE f.item_id = i.id)::boolean AS has_file,
       EXISTS (SELECT 1 FROM ref_notes n WHERE n.item_id = i.id)::boolean AS has_note
FROM ref_items i
WHERE i.library_id = sqlc.arg(library_id) AND i.deleted_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM ref_item_collections ic WHERE ic.item_id = i.id)
ORDER BY i.created_at DESC, i.id DESC;

-- name: RefListSearch :many
-- The records matching words, a DOI or a PMID. quick: the words only in
-- titles (weight A) and people and years (B), Zotero's "Title, Creator,
-- Year"; the index answers the whole vector first, the filter then reads
-- only those rows. The statements after this one take quick the same way.
SELECT i.id, i.key, i.type, i.title, i.authors, i.year, i.container, i.doi, i.pmid, i.tags, i.created_at,
       EXISTS (SELECT 1 FROM ref_files f WHERE f.item_id = i.id)::boolean AS has_file,
       EXISTS (SELECT 1 FROM ref_notes n WHERE n.item_id = i.id)::boolean AS has_note
FROM ref_items i
WHERE (i.search @@ websearch_to_tsquery('english', sqlc.arg(query)::text)
       OR i.doi = lower(sqlc.arg(query)::text) OR i.pmid = sqlc.arg(query)::text)
  AND (NOT sqlc.arg(quick)::boolean OR ts_filter(i.search, '{a,b}') @@ websearch_to_tsquery('english', sqlc.arg(query)::text)
       OR i.doi = lower(sqlc.arg(query)::text) OR i.pmid = sqlc.arg(query)::text)
  AND i.library_id = sqlc.arg(library_id) AND (i.deleted_at IS NOT NULL) = sqlc.arg(trash)::boolean
ORDER BY i.created_at DESC, i.id DESC;

-- name: RefListSearchIn :many
-- The records of any of the collections matching words, a DOI or a PMID.
SELECT i.id, i.key, i.type, i.title, i.authors, i.year, i.container, i.doi, i.pmid, i.tags, i.created_at,
       EXISTS (SELECT 1 FROM ref_files f WHERE f.item_id = i.id)::boolean AS has_file,
       EXISTS (SELECT 1 FROM ref_notes n WHERE n.item_id = i.id)::boolean AS has_note
FROM ref_items i
WHERE i.id IN (SELECT ic.item_id FROM ref_item_collections ic WHERE ic.collection_id = ANY(sqlc.arg(collections)::bigint[]))
  AND (i.search @@ websearch_to_tsquery('english', sqlc.arg(query)::text)
       OR i.doi = lower(sqlc.arg(query)::text) OR i.pmid = sqlc.arg(query)::text)
  AND (NOT sqlc.arg(quick)::boolean OR ts_filter(i.search, '{a,b}') @@ websearch_to_tsquery('english', sqlc.arg(query)::text)
       OR i.doi = lower(sqlc.arg(query)::text) OR i.pmid = sqlc.arg(query)::text)
  AND i.library_id = sqlc.arg(library_id) AND i.deleted_at IS NULL
ORDER BY i.created_at DESC, i.id DESC;

-- name: RefListSearchUnfiled :many
-- The records in no collection matching words, a DOI or a PMID.
SELECT i.id, i.key, i.type, i.title, i.authors, i.year, i.container, i.doi, i.pmid, i.tags, i.created_at,
       EXISTS (SELECT 1 FROM ref_files f WHERE f.item_id = i.id)::boolean AS has_file,
       EXISTS (SELECT 1 FROM ref_notes n WHERE n.item_id = i.id)::boolean AS has_note
FROM ref_items i
WHERE (i.search @@ websearch_to_tsquery('english', sqlc.arg(query)::text)
       OR i.doi = lower(sqlc.arg(query)::text) OR i.pmid = sqlc.arg(query)::text)
  AND (NOT sqlc.arg(quick)::boolean OR ts_filter(i.search, '{a,b}') @@ websearch_to_tsquery('english', sqlc.arg(query)::text)
       OR i.doi = lower(sqlc.arg(query)::text) OR i.pmid = sqlc.arg(query)::text)
  AND i.library_id = sqlc.arg(library_id) AND i.deleted_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM ref_item_collections ic WHERE ic.item_id = i.id)
ORDER BY i.created_at DESC, i.id DESC;

-- A picker in a document only draws one page. Match the same six
-- scopes as RefList, sharing just ids and dates between the count and
-- the sort. Read titles and authors only for the requested page. The
-- left join keeps the count even past the last page (id 0). In searches
-- each arm uses its own index and UNION counts an identifier also found
-- as a word once. Quick narrows only the full-text arm.

-- name: RefPage :many
WITH matches AS (
    SELECT i.id, i.created_at
    FROM ref_items i
    WHERE i.library_id = sqlc.arg(library_id)::bigint AND i.deleted_at IS NULL
)
SELECT tally.total, coalesce(i.id, 0)::bigint AS id, coalesce(i.title, '')::text AS title,
       coalesce(i.authors, '')::text AS authors, coalesce(i.year, 0)::int AS year,
       coalesce(i.container, '')::text AS container, coalesce(i.doi, '')::text AS doi, coalesce(i.pmid, '')::text AS pmid
FROM (SELECT count(*)::bigint AS total FROM matches) tally
LEFT JOIN (SELECT m.id FROM matches m ORDER BY m.created_at DESC, m.id DESC
           LIMIT sqlc.arg(max)::int OFFSET sqlc.arg(off)::int) page ON true
LEFT JOIN ref_items i ON i.id = page.id
ORDER BY i.created_at DESC, i.id DESC;

-- name: RefPageIn :many
WITH matches AS (
    SELECT i.id, i.created_at
    FROM ref_items i
    WHERE i.library_id = sqlc.arg(library_id)::bigint AND i.deleted_at IS NULL
      AND i.id IN (SELECT ic.item_id FROM ref_item_collections ic WHERE ic.collection_id = ANY(sqlc.arg(collections)::bigint[]))
)
SELECT tally.total, coalesce(i.id, 0)::bigint AS id, coalesce(i.title, '')::text AS title,
       coalesce(i.authors, '')::text AS authors, coalesce(i.year, 0)::int AS year,
       coalesce(i.container, '')::text AS container, coalesce(i.doi, '')::text AS doi, coalesce(i.pmid, '')::text AS pmid
FROM (SELECT count(*)::bigint AS total FROM matches) tally
LEFT JOIN (SELECT m.id FROM matches m ORDER BY m.created_at DESC, m.id DESC
           LIMIT sqlc.arg(max)::int OFFSET sqlc.arg(off)::int) page ON true
LEFT JOIN ref_items i ON i.id = page.id
ORDER BY i.created_at DESC, i.id DESC;

-- name: RefPageUnfiled :many
WITH matches AS (
    SELECT i.id, i.created_at
    FROM ref_items i
    WHERE i.library_id = sqlc.arg(library_id)::bigint AND i.deleted_at IS NULL
      AND NOT EXISTS (SELECT 1 FROM ref_item_collections ic WHERE ic.item_id = i.id)
)
SELECT tally.total, coalesce(i.id, 0)::bigint AS id, coalesce(i.title, '')::text AS title,
       coalesce(i.authors, '')::text AS authors, coalesce(i.year, 0)::int AS year,
       coalesce(i.container, '')::text AS container, coalesce(i.doi, '')::text AS doi, coalesce(i.pmid, '')::text AS pmid
FROM (SELECT count(*)::bigint AS total FROM matches) tally
LEFT JOIN (SELECT m.id FROM matches m ORDER BY m.created_at DESC, m.id DESC
           LIMIT sqlc.arg(max)::int OFFSET sqlc.arg(off)::int) page ON true
LEFT JOIN ref_items i ON i.id = page.id
ORDER BY i.created_at DESC, i.id DESC;

-- Parse the query just once. The index, the quick filter and (in
-- RefSearch) ranking use exactly the same tsquery. In a kept plan,
-- parsing again per matching row is costly for a common word.
-- name: RefPageSearch :many
WITH words_in AS MATERIALIZED (SELECT websearch_to_tsquery('english', sqlc.arg(query)::text) AS words),
eligible AS NOT MATERIALIZED (
    SELECT i.id, i.created_at, i.search, i.doi, i.pmid
    FROM ref_items i
    WHERE i.library_id = sqlc.arg(library_id)::bigint AND i.deleted_at IS NULL
), matches AS (
    SELECT e.id, e.created_at FROM eligible e
    WHERE e.search @@ (SELECT words FROM words_in)
      AND (NOT sqlc.arg(quick)::boolean OR ts_filter(e.search, '{a,b}') @@ (SELECT words FROM words_in))
    UNION
    SELECT e.id, e.created_at FROM eligible e WHERE e.doi IS NOT NULL AND e.doi = lower(sqlc.arg(query)::text)
    UNION
    SELECT e.id, e.created_at FROM eligible e WHERE e.pmid IS NOT NULL AND e.pmid = sqlc.arg(query)::text
)
SELECT tally.total, coalesce(i.id, 0)::bigint AS id, coalesce(i.title, '')::text AS title,
       coalesce(i.authors, '')::text AS authors, coalesce(i.year, 0)::int AS year,
       coalesce(i.container, '')::text AS container, coalesce(i.doi, '')::text AS doi, coalesce(i.pmid, '')::text AS pmid
FROM (SELECT count(*)::bigint AS total FROM matches) tally
LEFT JOIN (SELECT m.id FROM matches m ORDER BY m.created_at DESC, m.id DESC
           LIMIT sqlc.arg(max)::int OFFSET sqlc.arg(off)::int) page ON true
LEFT JOIN ref_items i ON i.id = page.id
ORDER BY i.created_at DESC, i.id DESC;

-- name: RefPageSearchIn :many
WITH words_in AS MATERIALIZED (SELECT websearch_to_tsquery('english', sqlc.arg(query)::text) AS words),
eligible AS NOT MATERIALIZED (
    SELECT i.id, i.created_at, i.search, i.doi, i.pmid
    FROM ref_items i
    WHERE i.library_id = sqlc.arg(library_id)::bigint AND i.deleted_at IS NULL
      AND i.id IN (SELECT ic.item_id FROM ref_item_collections ic WHERE ic.collection_id = ANY(sqlc.arg(collections)::bigint[]))
), matches AS (
    SELECT e.id, e.created_at FROM eligible e
    WHERE e.search @@ (SELECT words FROM words_in)
      AND (NOT sqlc.arg(quick)::boolean OR ts_filter(e.search, '{a,b}') @@ (SELECT words FROM words_in))
    UNION
    SELECT e.id, e.created_at FROM eligible e WHERE e.doi IS NOT NULL AND e.doi = lower(sqlc.arg(query)::text)
    UNION
    SELECT e.id, e.created_at FROM eligible e WHERE e.pmid IS NOT NULL AND e.pmid = sqlc.arg(query)::text
)
SELECT tally.total, coalesce(i.id, 0)::bigint AS id, coalesce(i.title, '')::text AS title,
       coalesce(i.authors, '')::text AS authors, coalesce(i.year, 0)::int AS year,
       coalesce(i.container, '')::text AS container, coalesce(i.doi, '')::text AS doi, coalesce(i.pmid, '')::text AS pmid
FROM (SELECT count(*)::bigint AS total FROM matches) tally
LEFT JOIN (SELECT m.id FROM matches m ORDER BY m.created_at DESC, m.id DESC
           LIMIT sqlc.arg(max)::int OFFSET sqlc.arg(off)::int) page ON true
LEFT JOIN ref_items i ON i.id = page.id
ORDER BY i.created_at DESC, i.id DESC;

-- name: RefPageSearchUnfiled :many
WITH words_in AS MATERIALIZED (SELECT websearch_to_tsquery('english', sqlc.arg(query)::text) AS words),
eligible AS NOT MATERIALIZED (
    SELECT i.id, i.created_at, i.search, i.doi, i.pmid
    FROM ref_items i
    WHERE i.library_id = sqlc.arg(library_id)::bigint AND i.deleted_at IS NULL
      AND NOT EXISTS (SELECT 1 FROM ref_item_collections ic WHERE ic.item_id = i.id)
), matches AS (
    SELECT e.id, e.created_at FROM eligible e
    WHERE e.search @@ (SELECT words FROM words_in)
      AND (NOT sqlc.arg(quick)::boolean OR ts_filter(e.search, '{a,b}') @@ (SELECT words FROM words_in))
    UNION
    SELECT e.id, e.created_at FROM eligible e WHERE e.doi IS NOT NULL AND e.doi = lower(sqlc.arg(query)::text)
    UNION
    SELECT e.id, e.created_at FROM eligible e WHERE e.pmid IS NOT NULL AND e.pmid = sqlc.arg(query)::text
)
SELECT tally.total, coalesce(i.id, 0)::bigint AS id, coalesce(i.title, '')::text AS title,
       coalesce(i.authors, '')::text AS authors, coalesce(i.year, 0)::int AS year,
       coalesce(i.container, '')::text AS container, coalesce(i.doi, '')::text AS doi, coalesce(i.pmid, '')::text AS pmid
FROM (SELECT count(*)::bigint AS total FROM matches) tally
LEFT JOIN (SELECT m.id FROM matches m ORDER BY m.created_at DESC, m.id DESC
           LIMIT sqlc.arg(max)::int OFFSET sqlc.arg(off)::int) page ON true
LEFT JOIN ref_items i ON i.id = page.id
ORDER BY i.created_at DESC, i.id DESC;

-- name: RefRowsByIDs :many
-- The list's rows of these records of a library (a duplicate group's).
SELECT i.id, i.key, i.type, i.title, i.authors, i.year, i.container, i.doi, i.pmid, i.tags, i.created_at,
       EXISTS (SELECT 1 FROM ref_files f WHERE f.item_id = i.id)::boolean AS has_file,
       EXISTS (SELECT 1 FROM ref_notes n WHERE n.item_id = i.id)::boolean AS has_note
FROM ref_items i
WHERE i.id = ANY(sqlc.arg(ids)::bigint[]) AND i.library_id = sqlc.arg(library_id) AND i.deleted_at IS NULL;

-- Parse the words once, as in RefPageSearch. Rank with the original
-- query in both modes.
-- name: RefSearch :many
-- Records matching words across the person's libraries, best first (the
-- header's search and its References group, the editor's search), a page
-- of the order at a time: the id ends it, so no record comes twice.
WITH words_in AS MATERIALIZED (SELECT websearch_to_tsquery('english', sqlc.arg(query)::text) AS words)
SELECT i.id, i.library_id, l.uid, i.key, i.csl, i.title, i.authors, i.year, i.container, i.doi, i.pmid,
       ts_rank(i.search, (SELECT words FROM words_in))::real AS rank
FROM ref_items i JOIN ref_libraries l ON l.id = i.library_id
WHERE i.library_id = ANY(sqlc.arg(libraries)::bigint[]) AND i.deleted_at IS NULL
  AND (i.search @@ (SELECT words FROM words_in)
       OR i.doi = lower(sqlc.arg(query)::text) OR i.pmid = sqlc.arg(query)::text)
  AND (NOT sqlc.arg(quick)::boolean OR ts_filter(i.search, '{a,b}') @@ (SELECT words FROM words_in)
       OR i.doi = lower(sqlc.arg(query)::text) OR i.pmid = sqlc.arg(query)::text)
ORDER BY rank DESC, i.year DESC NULLS LAST, i.id DESC
LIMIT sqlc.arg(max)::int OFFSET sqlc.arg(off)::int;

-- name: RefDuplicateKeys :many
-- Every record's duplicate keys, for finding duplicate groups in a library.
SELECT id, type, doi, pmid, isbn, title_key, year, first_author, check_state FROM ref_items
WHERE library_id = $1 AND deleted_at IS NULL ORDER BY id;

-- name: RefDuplicateCandidates :many
-- For one incoming record, take only rows that can match an identifier,
-- the same title or a close title in the same year. Duplicates are
-- judged in Go in the same order as RefDuplicateKeys. Only books ask
-- about ISBNs, and only records with an author can match close titles.
SELECT r.id, r.type, r.doi, r.pmid, r.isbn, r.title_key, r.year, r.first_author, r.check_state
FROM ref_items r JOIN (
    SELECT i.id FROM ref_items i WHERE i.library_id = sqlc.arg(library_id)::bigint
        AND i.doi IS NOT NULL AND i.doi = sqlc.arg(doi)::text
    UNION
    SELECT i.id FROM ref_items i WHERE i.library_id = sqlc.arg(library_id)::bigint
        AND i.pmid IS NOT NULL AND i.pmid = sqlc.arg(pmid)::text
    UNION
    SELECT i.id FROM ref_items i WHERE i.library_id = sqlc.arg(library_id)::bigint
        AND i.title_key <> '' AND i.title_key = sqlc.arg(title_key)::text
    UNION
    SELECT i.id FROM ref_items i WHERE i.library_id = sqlc.arg(library_id)::bigint
        AND sqlc.arg(fuzzy_year)::int > 0 AND i.year = sqlc.arg(fuzzy_year)::int AND i.first_author <> ''
    UNION
    SELECT i.id FROM ref_items i WHERE i.library_id = sqlc.arg(library_id)::bigint
        AND cardinality(sqlc.arg(isbn)::text[]) > 0 AND i.isbn && sqlc.arg(isbn)::text[]
) hits ON r.id = hits.id
WHERE r.deleted_at IS NULL
ORDER BY r.id;

-- name: RefDistinctPairs :many
-- The pairs of a library's records said not to be duplicates.
SELECT item_a, item_b FROM ref_distinct WHERE library_id = $1;

-- name: RefMarkDistinct :exec
-- Every pair of the records (all of the library) is said to be different.
INSERT INTO ref_distinct (item_a, item_b, library_id)
SELECT a.id, b.id, sqlc.arg(library_id)::bigint
FROM ref_items a JOIN ref_items b ON a.id < b.id
WHERE a.id = ANY(sqlc.arg(ids)::bigint[]) AND b.id = ANY(sqlc.arg(ids)::bigint[])
  AND a.library_id = sqlc.arg(library_id)::bigint AND b.library_id = sqlc.arg(library_id)::bigint
ON CONFLICT DO NOTHING;

-- name: RefUnmarkDistinct :exec
DELETE FROM ref_distinct
WHERE library_id = sqlc.arg(library_id)::bigint AND item_a = ANY(sqlc.arg(ids)::bigint[]) AND item_b = ANY(sqlc.arg(ids)::bigint[]);

-- Merging -------------------------------------------------------------

-- name: RefMergeCollections :exec
-- The kept record joins every collection the merged ones are in.
INSERT INTO ref_item_collections (item_id, collection_id)
SELECT sqlc.arg(keep)::bigint, ic.collection_id FROM ref_item_collections ic
WHERE ic.item_id = ANY(sqlc.arg(others)::bigint[])
ON CONFLICT DO NOTHING;

-- name: RefMergeNotes :exec
-- The merged records' notes, copied to the kept record (the copies keep
-- theirs, so a copy restored from the trash comes back whole).
INSERT INTO ref_notes (library_id, item_id, body, created_by, created_at, updated_at)
SELECT n.library_id, sqlc.arg(keep)::bigint, n.body, n.created_by, n.created_at, n.updated_at
FROM ref_notes n WHERE n.item_id = ANY(sqlc.arg(others)::bigint[]) ORDER BY n.created_at;

-- name: RefMergeFiles :exec
-- The merged records' linked files, linked to the kept record too.
INSERT INTO ref_files (item_id, file_id, added_by)
SELECT DISTINCT ON (f.file_id) sqlc.arg(keep)::bigint, f.file_id, f.added_by FROM ref_files f
WHERE f.item_id = ANY(sqlc.arg(others)::bigint[])
ON CONFLICT (item_id, file_id) DO NOTHING;

-- name: RefMergeAliases :exec
-- The merged records' keys, and the keys earlier merged into them, now
-- name the kept record.
WITH moved AS (
    UPDATE ref_item_aliases SET item_id = sqlc.arg(keep)::bigint WHERE item_id = ANY(sqlc.arg(others)::bigint[])
)
INSERT INTO ref_item_aliases (library_id, key, item_id)
SELECT i.library_id, i.key, sqlc.arg(keep)::bigint FROM ref_items i WHERE i.id = ANY(sqlc.arg(others)::bigint[])
ON CONFLICT (library_id, key) DO UPDATE SET item_id = excluded.item_id;

-- name: RefItemsByAlias :many
-- Lookup by library and former key for references merged into another
-- record. Resolve validates each library/key pair before sending it. A
-- merged record restored from the trash stands for itself again.
SELECT a.key AS alias, i.id, i.library_id, l.uid, i.key, i.csl
FROM unnest(sqlc.arg(refs)::text[]) AS r(ref)
JOIN ref_libraries l ON l.uid = split_part(r.ref, '/', 1)
JOIN ref_item_aliases a ON a.library_id = l.id AND a.key = split_part(r.ref, '/', 2)
JOIN ref_items i ON i.id = a.item_id
WHERE l.id = ANY(sqlc.arg(libraries)::bigint[])
  AND NOT EXISTS (SELECT 1 FROM ref_items b WHERE b.library_id = l.id AND b.key = a.key AND b.deleted_at IS NULL);

-- name: RefTrashItems :exec
UPDATE ref_items SET deleted_at = now() WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND library_id = sqlc.arg(library_id) AND deleted_at IS NULL;

-- name: RefRestoreItems :exec
UPDATE ref_items SET deleted_at = NULL WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND library_id = sqlc.arg(library_id);

-- name: RefEmptyTrash :execrows
DELETE FROM ref_items WHERE library_id = $1 AND deleted_at IS NOT NULL;

-- name: RefSetTags :exec
UPDATE ref_items SET tags = $2, updated_at = now() WHERE id = $1;

-- name: RefLibraryTags :many
SELECT t.tag::text AS tag, count(*)::bigint AS items
FROM ref_items i, unnest(i.tags) AS t(tag)
WHERE i.library_id = $1 AND i.deleted_at IS NULL
GROUP BY t.tag ORDER BY lower(t.tag);

-- name: RefKeysOfLibrary :many
-- Every key in a library (trash and merged keys included), so new keys
-- are drawn clear of them before a batch of inserts.
SELECT i.key FROM ref_items i WHERE i.library_id = sqlc.arg(library_id)::bigint
UNION ALL
SELECT a.key FROM ref_item_aliases a WHERE a.library_id = sqlc.arg(library_id)::bigint;

-- Collections of records -------------------------------------------------

-- name: RefAddToCollection :exec
INSERT INTO ref_item_collections (item_id, collection_id)
SELECT i.id, sqlc.arg(collection_id)::bigint FROM ref_items i
WHERE i.id = ANY(sqlc.arg(ids)::bigint[]) AND i.library_id = sqlc.arg(library_id)
ON CONFLICT DO NOTHING;

-- name: RefRemoveFromCollection :exec
DELETE FROM ref_item_collections WHERE collection_id = sqlc.arg(collection_id)::bigint AND item_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: RefCollectionsOfItem :many
SELECT collection_id FROM ref_item_collections WHERE item_id = $1 ORDER BY collection_id;

-- Notes -------------------------------------------------------------

-- name: RefNotesOfItem :many
SELECT id, item_id, collection_id, body, created_by, created_at, updated_at FROM ref_notes WHERE item_id = $1 ORDER BY created_at;

-- name: RefNotesOfCollection :many
SELECT id, item_id, collection_id, body, created_by, created_at, updated_at FROM ref_notes WHERE collection_id = $1 ORDER BY created_at;

-- name: RefNoteTexts :many
SELECT body FROM ref_notes WHERE item_id = $1 ORDER BY created_at;

-- name: RefCreateNote :one
INSERT INTO ref_notes (library_id, item_id, collection_id, body, created_by) VALUES ($1, $2, $3, $4, $5)
RETURNING id, item_id, collection_id, body, created_by, created_at, updated_at;

-- name: RefUpdateNote :one
UPDATE ref_notes SET body = $2, updated_at = now() WHERE id = $1
RETURNING id, item_id, collection_id, body, created_by, created_at, updated_at;

-- name: RefNote :one
SELECT id, item_id, collection_id, body, created_by, created_at, updated_at FROM ref_notes WHERE id = $1;

-- name: RefDeleteNote :exec
DELETE FROM ref_notes WHERE id = $1;

-- Files -------------------------------------------------------------

-- name: RefFilesOfItem :many
SELECT id, item_id, file_id, created_at FROM ref_files WHERE item_id = $1 ORDER BY created_at;

-- name: RefLinkFile :one
INSERT INTO ref_files (item_id, file_id, added_by) VALUES ($1, $2, $3)
ON CONFLICT (item_id, file_id) DO UPDATE SET item_id = excluded.item_id
RETURNING id, item_id, file_id, created_at;

-- name: RefUnlinkFile :exec
DELETE FROM ref_files WHERE id = $1;

-- name: RefItemsOfFile :many
-- The records in the given libraries that link a file (a PDF opened in
-- the reader names its reference).
SELECT i.id, i.library_id, i.title FROM ref_files f JOIN ref_items i ON i.id = f.item_id
WHERE f.file_id = $1 AND i.library_id = ANY(sqlc.arg(libraries)::bigint[]) AND i.deleted_at IS NULL;

-- name: RefItemsByPMIDs :many
-- The person's records of these PubMed papers (a PubMed search marks
-- what is in a library already).
SELECT id, pmid, library_id FROM ref_items
WHERE library_id = ANY(sqlc.arg(libraries)::bigint[]) AND pmid = ANY(sqlc.arg(pmids)::text[]) AND deleted_at IS NULL;

-- Settings ----------------------------------------------------------------

-- name: RefUserNCBIKey :one
SELECT ncbi_key FROM ref_user_settings WHERE user_id = $1;

-- name: RefSetUserNCBIKey :exec
INSERT INTO ref_user_settings (user_id, ncbi_key) VALUES ($1, $2)
ON CONFLICT (user_id) DO UPDATE SET ncbi_key = excluded.ncbi_key, updated_at = now();

-- name: RefItemsForCiting :many
-- A document names records by id or by library uid and item key. Keep
-- each lookup on its own index, then read the CSL once per record,
-- even when asked both ways. An empty set of URIs needs no item scan.
WITH wanted AS (
    SELECT i.id FROM ref_items i
    WHERE i.id = ANY(sqlc.arg(ids)::bigint[]) AND i.library_id = ANY(sqlc.arg(libraries)::bigint[])
    UNION
    SELECT i.id FROM unnest(sqlc.arg(refs)::text[]) AS r(ref)
    JOIN ref_libraries l ON l.uid = split_part(r.ref, '/', 1)
    JOIN ref_items i ON i.library_id = l.id AND i.key = split_part(r.ref, '/', 2)
    WHERE l.id = ANY(sqlc.arg(libraries)::bigint[])
)
SELECT i.id, i.library_id, l.uid, i.key, i.csl
FROM wanted w JOIN ref_items i ON i.id = w.id JOIN ref_libraries l ON l.id = i.library_id;

-- Checks at the sources (references/check.go).

-- name: RefCheckDue :many
-- The records the background pass checks next: never checked, or their
-- source could not be asked and its wait is over. Records waiting for
-- their source's data (an import's) come before the library's old ones.
SELECT id, csl, extra, updated_at, check_fill, check_tries FROM ref_items
WHERE check_state IN ('pending', 'unreachable') AND deleted_at IS NULL AND (check_after IS NULL OR check_after <= now())
ORDER BY check_fill DESC, id
LIMIT sqlc.arg(max_rows);

-- name: RefItemForCheck :one
-- A record read again to store its check, held until the transaction
-- ends so an edit made meanwhile is not overwritten.
SELECT id, csl, extra, tags, updated_at, deleted_at, check_fill FROM ref_items WHERE id = $1 FOR UPDATE;

-- name: RefSetCheck :exec
UPDATE ref_items SET check_state = sqlc.arg(check_state), check_source = sqlc.arg(check_source),
    check_fill = sqlc.arg(check_fill), check_tries = sqlc.arg(check_tries), check_after = sqlc.narg(check_after),
    checked_at = CASE WHEN sqlc.arg(check_state)::text = 'pending' THEN NULL ELSE now() END
WHERE id = sqlc.arg(id);

-- name: RefCheckEdited :exec
-- A person edited the record: the source's record no longer replaces
-- it, and with reset (the identifier it is checked by changed) it is
-- checked again.
UPDATE ref_items SET check_fill = false,
    check_state = CASE WHEN sqlc.arg(reset)::boolean THEN 'pending' ELSE check_state END,
    check_source = CASE WHEN sqlc.arg(reset)::boolean THEN '' ELSE check_source END,
    check_tries = CASE WHEN sqlc.arg(reset)::boolean THEN 0 ELSE check_tries END,
    check_after = CASE WHEN sqlc.arg(reset)::boolean THEN NULL ELSE check_after END,
    checked_at = CASE WHEN sqlc.arg(reset)::boolean THEN NULL ELSE checked_at END
WHERE id = sqlc.arg(id);

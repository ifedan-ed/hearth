-- The content index (internal/index). The search itself is written in
-- internal/index/search.go (its filter is built per person); these are
-- the indexer's and the admin view's statements.

-- name: IndexSettings :one
-- The row the migration wrote (made again with its defaults if a test
-- emptied the table).
WITH made AS (INSERT INTO index_settings DEFAULT VALUES ON CONFLICT (id) DO NOTHING RETURNING *)
SELECT * FROM made UNION ALL SELECT * FROM index_settings WHERE id LIMIT 1;

-- name: SetIndexSettings :one
-- Invalidate only texts with parts crossing the changed boundary. A
-- worker finishing an earlier batch checks the setting before publishing.
WITH previous AS (SELECT embed_pages FROM index_settings WHERE id FOR UPDATE),
reset AS (
    UPDATE index_docs d SET vec_model = ''
    WHERE d.vec_model <> ''
      AND d.hash IN (SELECT hash FROM index_parts CROSS JOIN previous p
                     WHERE p.embed_pages <> sqlc.arg(embed_pages)::int
                       AND substring(heading FROM '^Page ([0-9]{1,5})$')::int
                       BETWEEN least(p.embed_pages, sqlc.arg(embed_pages)::int) + 1
                           AND greatest(p.embed_pages, sqlc.arg(embed_pages)::int))
)
UPDATE index_settings
SET enabled = sqlc.arg(enabled), embed_model = sqlc.arg(embed_model), embed_min_score = sqlc.arg(embed_min_score), rate_day = sqlc.arg(rate_day),
    rate_night = sqlc.arg(rate_night), ocr = sqlc.arg(ocr), ocr_mail = sqlc.arg(ocr_mail), ocr_rate_day = sqlc.arg(ocr_rate_day), ocr_rate_night = sqlc.arg(ocr_rate_night),
    signals = sqlc.arg(signals), embed_pages = sqlc.arg(embed_pages), updated_at = now()
WHERE id AND EXISTS (SELECT 1 FROM previous)
RETURNING *;

-- name: IndexText :one
SELECT * FROM index_texts WHERE hash = $1;

-- name: AddIndexText :exec
-- reader: the page reader's version for a PDF's text read now
-- (pdfpage.Version); 0 for any other text, stored as 1 like the texts
-- from before the column.
INSERT INTO index_texts (hash, state, reason, ocr_wanted, chars, cut, read_ms, reader)
VALUES ($1, $2, $3, $4, $5, $6, $7, greatest(sqlc.arg(reader)::int, 1))
ON CONFLICT (hash) DO NOTHING;

-- name: SetIndexTextReader :exec
-- A text read again by a newer reader that kept what it had (the new
-- reading found nothing to store): not read again for that reader.
UPDATE index_texts SET reader = sqlc.arg(reader)::int WHERE hash = sqlc.arg(hash)::bytea AND reader < sqlc.arg(reader)::int;

-- name: AddIndexParts :exec
-- A text's parts in one statement. Each part's words (tsv: the heading
-- weighted above the body) are a generated column, computed by Postgres
-- from the two texts (migration 00192), so nothing here names it.
INSERT INTO index_parts (hash, n, heading, body)
SELECT sqlc.arg(hash)::bytea, i - 1, (sqlc.arg(headings)::text[])[i], (sqlc.arg(bodies)::text[])[i]
FROM generate_series(1, cardinality(sqlc.arg(bodies)::text[])) AS i
ON CONFLICT (hash, n) DO NOTHING;

-- name: IndexPartsOf :many
SELECT n, heading, body FROM index_parts WHERE hash = $1 ORDER BY n;

-- name: IndexPartsBatch :many
SELECT n, heading, body FROM index_parts WHERE hash = $1 AND n > $2 ORDER BY n LIMIT 256;

-- name: IndexDoc :one
SELECT id, kind, ref, scope, dirs, title, path, mime, people, doc_date, size, etag, hash, state, reason, vec_model, indexed_at FROM index_docs WHERE kind = $1 AND ref = $2;

-- name: PutIndexDoc :one
-- A document's place, description and state, written whole each time it
-- is indexed (the source reads it fresh).
INSERT INTO index_docs (kind, ref, scope, dirs, title, path, mime, people, doc_date, size, etag, hash, state, reason, title_tsv, indexed_at)
VALUES (sqlc.arg(kind), sqlc.arg(ref), sqlc.arg(scope), sqlc.arg(dirs), sqlc.arg(title), sqlc.arg(path), sqlc.arg(mime),
        sqlc.arg(people), sqlc.arg(doc_date), sqlc.arg(size), sqlc.arg(etag), sqlc.narg(hash), sqlc.arg(state), sqlc.arg(reason),
        to_tsvector('english', sqlc.arg(title_words)::text), now())
ON CONFLICT (kind, ref) DO UPDATE SET
    scope = excluded.scope, dirs = excluded.dirs, title = excluded.title, path = excluded.path, mime = excluded.mime,
    people = excluded.people, doc_date = excluded.doc_date, size = excluded.size, etag = excluded.etag, hash = excluded.hash,
    state = excluded.state, reason = excluded.reason, title_tsv = excluded.title_tsv, indexed_at = now(),
    -- Other bytes: the vectors of the old ones are wrong.
    vec_model = CASE WHEN index_docs.hash IS DISTINCT FROM excluded.hash THEN '' ELSE index_docs.vec_model END
RETURNING id, vec_model;

-- name: SetIndexDocState :exec
UPDATE index_docs SET state = $3, reason = $4 WHERE kind = $1 AND ref = $2;

-- name: SetIndexDocVectors :exec
-- Its vectors are in a model's collection, for the text they were made
-- from ('' clears): a text changed meanwhile keeps its row waiting.
UPDATE index_docs SET vec_model = sqlc.arg(vec_model) WHERE index_docs.id = sqlc.arg(id) AND hash IS NOT DISTINCT FROM sqlc.narg(hash)
AND (sqlc.arg(pages)::int = 0 OR EXISTS (SELECT 1 FROM index_settings s WHERE s.id AND s.embed_pages = sqlc.arg(pages)::int AND s.embed_model = sqlc.arg(vec_model) FOR SHARE));

-- name: IndexDocEmbedded :exec
-- The embedding job's SetIndexDocVectors: also only while the document is
-- where its points say. One moved meanwhile keeps its row waiting, and is
-- embedded again for its new place.
UPDATE index_docs SET vec_model = sqlc.arg(vec_model) WHERE index_docs.id = sqlc.arg(id) AND hash = sqlc.arg(hash)
AND scope = sqlc.arg(scope) AND dirs = sqlc.arg(dirs)
AND EXISTS (SELECT 1 FROM index_settings s WHERE s.id AND s.embed_pages = sqlc.arg(pages)::int AND s.embed_model = sqlc.arg(vec_model) FOR SHARE);

-- name: IndexTwin :one
-- Another document with the same bytes whose vectors are already in this
-- model's collection: a copy takes its vectors instead of embedding.
SELECT id FROM index_docs WHERE hash = sqlc.arg(hash) AND vec_model = sqlc.arg(model) AND id <> sqlc.arg(id) LIMIT 1;

-- name: ForgetIndexDocs :many
DELETE FROM index_docs WHERE kind = ANY(sqlc.arg(kinds)::text[]) AND ref = ANY(sqlc.arg(refs)::text[]) RETURNING id;

-- name: ForgetIndexDocsUnder :many
-- Everything under a folder (it was deleted or went to the trash).
DELETE FROM index_docs WHERE dirs @> ARRAY[sqlc.arg(dir)::bigint] RETURNING id;

-- name: ForgetIndexScope :many
DELETE FROM index_docs WHERE scope = $1 RETURNING id;

-- name: ForgetOrphanTexts :execrows
-- Texts no document holds any more (their parts go with them).
DELETE FROM index_texts t WHERE NOT EXISTS (SELECT 1 FROM index_docs d WHERE d.hash = t.hash);

-- name: IndexCounts :many
SELECT state, count(*)::bigint AS docs FROM index_docs GROUP BY state;

-- name: IndexSizes :one
SELECT (SELECT count(*) FROM index_parts)::bigint AS parts,
       (SELECT count(*) FROM index_texts)::bigint AS texts,
       (SELECT coalesce(sum(chars), 0) FROM index_texts)::bigint AS chars,
       (SELECT count(*) FROM index_docs WHERE state = 'ready' AND vec_model = sqlc.arg(model)::text)::bigint AS with_vectors,
       (SELECT count(*) FROM index_parts p JOIN index_docs d ON d.hash = p.hash
         WHERE d.state = 'ready' AND d.vec_model <> sqlc.arg(model)::text)::bigint AS parts_to_embed;

-- name: IndexProblems :many
-- What the admin view lists: documents not indexed, with the reason. Of
-- mail only the mailbox, never a subject or a file's name, and not what
-- waits for recognition, which the view counts by its switch.
SELECT kind, ref, (CASE WHEN kind = 'mail' THEN split_part(path, '/', 1) ELSE path END)::text AS path, state, reason, indexed_at FROM index_docs
WHERE state IN ('failed', 'skipped', 'waiting') AND NOT (kind = 'mail' AND state = 'waiting')
ORDER BY (state = 'failed') DESC, indexed_at DESC LIMIT sqlc.arg(lim);

-- name: IndexFeed :one
SELECT seq, last_id, caught_up_at FROM index_feeds WHERE storage_key = $1;

-- name: StartIndexFeed :exec
INSERT INTO index_feeds (storage_key) VALUES ($1) ON CONFLICT (storage_key) DO NOTHING;

-- name: RestartIndexFeeds :exec
UPDATE index_feeds SET seq = -1, last_id = 0, caught_up_at = NULL;

-- name: SetIndexFeed :exec
UPDATE index_feeds SET seq = sqlc.arg(seq), last_id = sqlc.arg(last_id),
    caught_up_at = CASE WHEN sqlc.arg(caught_up)::boolean THEN coalesce(caught_up_at, now()) ELSE caught_up_at END
WHERE storage_key = sqlc.arg(storage_key);

-- name: IndexFeedsBehind :one
SELECT count(*)::bigint FROM index_feeds WHERE caught_up_at IS NULL;

-- name: IndexFeedEntries :many
-- What changed in a storage after a number (the sync feed's own order:
-- a reader that sees number N sees every change below it).
SELECT id, path, is_dir, change_seq, placed_seq, updated_at FROM fs_entries
WHERE storage_key = sqlc.arg(storage_key) AND (change_seq, id) > (sqlc.arg(seq)::bigint, sqlc.arg(last_id)::bigint)
ORDER BY change_seq, id LIMIT sqlc.arg(lim);

-- name: IndexFeedGone :many
-- Entries that left a storage between two numbers (moved, to the trash,
-- deleted).
SELECT entry_id, reason FROM fs_gone
WHERE storage_key = sqlc.arg(storage_key) AND seq > sqlc.arg(after) AND seq <= sqlc.arg(upto);

-- name: IndexFilesUnder :many
-- The files under a folder of a storage (it moved or came back from the
-- trash), in pages.
SELECT id FROM fs_entries
WHERE storage_key = sqlc.arg(storage_key) AND NOT is_dir AND starts_with(path, sqlc.arg(prefix)::text) AND id > sqlc.arg(after)
ORDER BY id LIMIT sqlc.arg(lim);

-- name: IndexStorages :many
-- The storages files are indexed from: homes, team folders, spaces'
-- libraries (external storages and trash are not).
SELECT DISTINCT storage_key FROM fs_entries
WHERE storage_key LIKE 'home:%' OR storage_key LIKE 'tf:%' OR storage_key LIKE 'lib:%';

-- name: IndexStaleFiles :many
-- File documents whose entry is gone, elsewhere or changed without the
-- feed saying so (reconcile), in pages.
SELECT d.id, d.kind, d.ref, (e.id IS NULL OR e.storage_key <> d.scope)::boolean AS gone FROM index_docs d
LEFT JOIN fs_entries e ON e.id = d.ref::bigint
WHERE d.kind IN ('file', 'note') AND d.id > sqlc.arg(after)
  AND (e.id IS NULL OR e.storage_key <> d.scope OR e.etag <> d.etag)
ORDER BY d.id LIMIT sqlc.arg(lim);

-- name: IndexExcludedOf :many
SELECT entry_id FROM index_excluded WHERE user_id = $1;

-- name: AddIndexExcluded :exec
INSERT INTO index_excluded (user_id, entry_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: RemoveIndexExcluded :exec
DELETE FROM index_excluded WHERE user_id = $1 AND entry_id = $2;

-- name: IndexIsExcluded :one
-- Whether any of these folders (a file's chain) is kept out by its owner.
SELECT EXISTS (SELECT 1 FROM index_excluded WHERE user_id = sqlc.arg(user_id) AND entry_id = ANY(sqlc.arg(chain)::bigint[]))::boolean;

-- name: IndexFeedsLagging :many
-- Storages whose change feed has numbers the index has not read (a
-- change whose nudge was lost): the sweep queues them.
SELECT h.storage_key FROM fs_feed_heads h
LEFT JOIN index_feeds f ON f.storage_key = h.storage_key
WHERE (h.storage_key LIKE 'home:%' OR h.storage_key LIKE 'tf:%' OR h.storage_key LIKE 'lib:%')
  AND h.seq > coalesce(f.seq, -1);

-- name: IndexDocsToEmbed :many
-- Ready documents whose vectors are not in this model's collection, with
-- what their points carry (the embedding job's page).
SELECT id, kind, ref, scope, dirs, title, people, doc_date, hash FROM index_docs
WHERE state = 'ready' AND vec_model <> sqlc.arg(model) AND hash IS NOT NULL
ORDER BY id LIMIT sqlc.arg(lim);

-- name: IndexDocsToEmbedCount :one
SELECT count(*)::bigint FROM index_docs WHERE state = 'ready' AND vec_model <> sqlc.arg(model);

-- name: ForgetIndexVectors :exec
-- A model's collection was made again (an older layout): every document
-- it held is embedded again.
UPDATE index_docs SET vec_model = '' WHERE vec_model = sqlc.arg(model);

-- Text recognition (step S2b; internal/index ocr.go).

-- name: IndexOCRDocs :many
-- Documents holding a text, to read its bytes from (any of them: they
-- are the same bytes).
SELECT kind, ref FROM index_docs WHERE hash = $1 ORDER BY id LIMIT 8;

-- name: AddIndexOCRPage :exec
-- One page's words and the model that read them, and how far the text
-- has come. Only while the text still waits: a page read after a text
-- was finished another way (its failure recorded) changes nothing.
WITH page AS (
    INSERT INTO index_ocr_pages (hash, page, text, model)
    SELECT sqlc.arg(hash)::bytea, sqlc.arg(page)::int, sqlc.arg(text)::text, sqlc.arg(model)::text
    WHERE EXISTS (SELECT 1 FROM index_texts WHERE hash = sqlc.arg(hash)::bytea AND ocr_wanted)
    ON CONFLICT (hash, page) DO UPDATE SET text = excluded.text, model = excluded.model
)
UPDATE index_texts SET ocr_pages = sqlc.arg(pages)::int, ocr_done = greatest(ocr_done, sqlc.arg(page)::int),
    read_ms = read_ms + sqlc.arg(read_ms)::int
WHERE hash = sqlc.arg(hash)::bytea AND ocr_wanted;

-- name: IndexOCRPages :many
SELECT page, text FROM index_ocr_pages WHERE hash = $1 ORDER BY page;

-- name: FinishIndexOCR :execrows
-- Recognition is over for a text: ready (its parts are written in the
-- same transaction), none (no words found) or failed, with the reason.
-- The models that read its pages are kept, in page order; the pages'
-- rows go.
WITH models AS (
    SELECT coalesce(array_agg(model ORDER BY page), '{}')::text[] AS m FROM index_ocr_pages WHERE hash = sqlc.arg(hash)::bytea
), gone AS (DELETE FROM index_ocr_pages WHERE hash = sqlc.arg(hash)::bytea)
UPDATE index_texts SET state = sqlc.arg(state), reason = sqlc.arg(reason), ocr_wanted = false, ocr = true, ocr_again = false,
    ocr_models = (SELECT m FROM models), chars = sqlc.arg(chars), cut = sqlc.arg(cut), read_at = now()
WHERE hash = sqlc.arg(hash)::bytea AND ocr_wanted;

-- name: DeleteIndexParts :exec
-- A text read again: its old parts go in the transaction that writes
-- the new ones.
DELETE FROM index_parts WHERE hash = $1;

-- name: ForgetIndexTextVectors :exec
-- A text read again: the documents holding it are embedded again.
UPDATE index_docs SET vec_model = '' WHERE hash = $1 AND vec_model <> '';

-- name: MarkIndexOCRAgain :execrows
-- Texts read by a reader other than the small model (ocrs before
-- 2026-11-28, tiny while the server was busy) are read again, newest
-- first, at most lim at a time; one given up on waits a day. Their old
-- text stays findable until the new one replaces it.
UPDATE index_texts SET ocr_wanted = true, ocr_again = true, ocr_done = 0, ocr_pages = 0
WHERE hash IN (
    SELECT hash FROM index_texts t
    WHERE ocr AND NOT ocr_wanted AND NOT (ocr_models <@ '{small}'::text[])
      AND (ocr_reread_at IS NULL OR ocr_reread_at < now() - interval '1 day')
      AND EXISTS (SELECT 1 FROM index_docs d WHERE d.hash = t.hash
        AND CASE WHEN d.kind = 'mail' THEN sqlc.arg(mail)::boolean ELSE sqlc.arg(others)::boolean END)
    ORDER BY read_at DESC LIMIT sqlc.arg(lim)
);

-- name: IndexOCRFirstWaiting :one
-- Whether any text waits for its first reading (reading again waits for
-- none to).
SELECT EXISTS (SELECT 1 FROM index_texts WHERE ocr_wanted AND NOT ocr_again)::boolean;

-- name: CountIndexOCRAgain :one
-- Texts being read again now.
SELECT count(*)::bigint FROM index_texts WHERE ocr_again;

-- name: RetryFailedIndexOCR :many
-- Texts whose recognition failed for good (a reader that crashed or ran
-- out of memory) wait for it again from their first page, for `hearth
-- index ocr-retry` after the cause is fixed. A text too large to read is
-- left failed: reading it again would only fail again. The hashes come
-- back so their documents are indexed again (waiting, page 1 queued).
WITH gone AS (
    DELETE FROM index_ocr_pages p USING index_texts t
    WHERE p.hash = t.hash AND t.state = 'failed' AND t.ocr AND t.reason LIKE 'text recognition: %'
      AND t.reason <> 'text recognition: ' || sqlc.arg(too_big)::text
)
UPDATE index_texts SET state = 'none', reason = '', ocr_wanted = true, ocr_again = false, ocr_done = 0, ocr_pages = 0,
    ocr_models = '{}', ocr_reread_at = NULL, read_at = now()
WHERE state = 'failed' AND ocr AND reason LIKE 'text recognition: %'
  AND reason <> 'text recognition: ' || sqlc.arg(too_big)::text
RETURNING hash;

-- name: GiveUpIndexOCRAgain :execrows
-- Reading a text again is given up (the server is busy, or a page
-- failed): it keeps its old text and readers, and waits a day.
WITH gone AS (DELETE FROM index_ocr_pages WHERE hash = sqlc.arg(hash)::bytea)
UPDATE index_texts SET ocr_wanted = false, ocr_again = false, ocr_done = 0, ocr_reread_at = now()
WHERE hash = sqlc.arg(hash)::bytea AND ocr_again;

-- name: SetIndexDocsReason :exec
-- The reason the documents of a text still wait (its recognition's
-- progress, for the admin's list).
UPDATE index_docs SET reason = sqlc.arg(reason) WHERE hash = sqlc.arg(hash) AND state = 'waiting' AND reason <> sqlc.arg(reason);

-- name: IndexOCRDue :many
-- Texts waiting for recognition with no job queued for their next page
-- (the sweep's; new ones are queued when they are found): the oldest
-- first. The job's key is the text's hash and the page. Only texts that
-- may be read now: mail's attachments have a switch of their own (mail),
-- everything else the other (others).
SELECT t.hash, t.ocr_done, t.ocr_again FROM index_texts t
WHERE t.ocr_wanted AND NOT EXISTS (
    SELECT 1 FROM jobs j WHERE j.kind = 'index.ocr' AND j.key = encode(t.hash, 'hex') || ':' || (t.ocr_done + 1)
      AND j.state IN ('pending', 'running'))
  AND EXISTS (SELECT 1 FROM index_docs d WHERE d.hash = t.hash
    AND CASE WHEN d.kind = 'mail' THEN sqlc.arg(mail)::boolean ELSE sqlc.arg(others)::boolean END)
ORDER BY t.read_at LIMIT sqlc.arg(lim);

-- name: IndexOCRCounts :one
-- The admin's figures: documents whose text waits for recognition, the
-- pages read of those so far, texts recognised, and the pages to be
-- read again by the small model (pages read by ocrs or tiny).
SELECT (SELECT count(*) FROM index_docs d JOIN index_texts t ON t.hash = d.hash WHERE t.ocr_wanted AND NOT t.ocr_again)::bigint AS docs_left,
       (SELECT coalesce(sum(ocr_done), 0) FROM index_texts WHERE ocr_wanted AND NOT ocr_again)::bigint AS pages_read,
       (SELECT count(*) FROM index_texts WHERE ocr)::bigint AS recognised,
       (SELECT coalesce(sum(cardinality(ocr_models)), 0) FROM index_texts WHERE ocr AND NOT (ocr_models <@ '{small}'::text[]))::bigint AS reread_pages;

-- name: SetIndexDocsWaitReason :exec
-- Documents whose text waits for recognition say so (the sweep's:
-- documents found before recognition was built, or while it was off,
-- said otherwise); a page count already shown stays. After the first
-- sweep it changes nothing (index_docs_state keeps it to waiting rows).
UPDATE index_docs d SET reason = sqlc.arg(reason)
FROM index_texts t
WHERE t.hash = d.hash AND t.ocr_wanted AND d.state = 'waiting' AND d.reason <> sqlc.arg(reason) AND d.reason NOT LIKE 'text recognition:%'
  AND CASE WHEN d.kind = 'mail' THEN sqlc.arg(mail)::boolean ELSE sqlc.arg(others)::boolean END;

-- name: IndexScopeCounts :many
-- How many messages of each of these mailboxes have been read (its progress
-- in the Mail settings), a blank one and one that could not be read too:
-- nothing more comes of them. Their attachments, whose refs have a third
-- part, are not counted.
SELECT scope, count(*)::int AS ready FROM index_docs
WHERE scope = ANY(sqlc.arg(scopes)::text[]) AND state IN ('ready', 'skipped', 'failed') AND split_part(ref, ':', 3) = '' GROUP BY scope;

-- name: IndexDocFacts :many
-- What a source shows of documents it does not keep itself (a mail lives
-- on its mail server): title and date as indexed.
SELECT id, title, path, mime, doc_date, size FROM index_docs WHERE id = ANY(sqlc.arg(ids)::bigint[]);

-- name: IndexMailAttachments :many
-- The attachments the index holds of these messages of a mailbox (a
-- message was deleted: they go with it; one is read by its name).
SELECT ref, title, state FROM index_docs
WHERE scope = sqlc.arg(scope) AND kind = 'mail' AND split_part(ref, ':', 3) <> ''
  AND split_part(ref, ':', 2) = ANY(sqlc.arg(emails)::text[])
ORDER BY id;

-- name: IndexMailPicturesWaiting :many
-- Pictures in mail not fetched yet, as their words were not to be read
-- (ocr_mail was off): queued when it is turned on.
SELECT ref FROM index_docs
WHERE kind = 'mail' AND state = 'waiting' AND hash IS NULL ORDER BY doc_date DESC;

-- name: IndexOCRMayRead :one
-- Whether a text may be read now: mail's switch for a text an attachment
-- holds, the other for one anything else holds.
SELECT EXISTS (SELECT 1 FROM index_docs d WHERE d.hash = sqlc.arg(hash)
  AND CASE WHEN d.kind = 'mail' THEN sqlc.arg(mail)::boolean ELSE sqlc.arg(others)::boolean END)::boolean;

-- name: IndexOCRWaiting :one
-- Documents waiting for recognition, mail's attachments apart from the
-- rest: what turning on either switch would read.
SELECT count(*) FILTER (WHERE d.kind = 'mail')::bigint AS mail, count(*) FILTER (WHERE d.kind <> 'mail')::bigint AS others
FROM index_docs d LEFT JOIN index_texts t ON t.hash = d.hash
WHERE d.state = 'waiting' AND (d.hash IS NULL OR t.ocr_wanted);

-- name: IndexPimLagging :many
-- Calendars and address books changed since the index last compared
-- them (internal/index/pimsrc: the sweep, which finds what a lost nudge
-- missed); a collection never compared counts.
SELECT c.id, c.sync_token FROM pim_collections c
LEFT JOIN index_feeds f ON f.storage_key = 'pim:' || c.id
WHERE c.kind <> 'subscription' AND c.sync_token > coalesce(f.seq, -1)
ORDER BY c.id;

-- name: IndexPimStale :many
-- One collection's objects against its documents: an object with no
-- document or another etag (stale), and a document whose object left
-- the collection (gone).
SELECT coalesce(o.id::text, d.ref)::text AS ref, coalesce(o.component, '')::text AS component, (o.id IS NULL)::boolean AS gone
FROM (SELECT po.id, po.etag, po.component FROM pim_objects po
      WHERE po.collection_id = sqlc.arg(collection_id) AND po.component IN ('VEVENT', 'VTODO', 'VCARD')) o
FULL JOIN (SELECT x.ref, x.etag FROM index_docs x
      WHERE x.scope = sqlc.arg(scope) AND x.kind IN ('event', 'task', 'contact')) d ON d.ref = o.id::text
WHERE o.id IS NULL OR d.ref IS NULL OR d.etag <> o.etag;

-- name: IndexPimScopesGone :many
-- Scopes of calendars and address books that no longer exist (deleted
-- with their owner, or by them): their documents are forgotten.
SELECT DISTINCT d.scope FROM index_docs d
WHERE d.scope >= 'pim:' AND d.scope < 'pim;'
  AND NOT EXISTS (SELECT 1 FROM pim_collections c WHERE c.kind <> 'subscription' AND 'pim:' || c.id = d.scope);

-- name: IndexStalePages :many
-- Published space pages the index does not hold as they are now (never
-- indexed, or published again since: the published major version is the
-- document's etag); every published page when all is set. In pages by id.
SELECT p.id FROM space_pages p
LEFT JOIN index_docs d ON d.kind = 'page' AND d.ref = p.id::text
WHERE p.pub_content IS NOT NULL AND p.deleted_at IS NULL AND p.id > sqlc.arg(after)
  AND (sqlc.arg(every)::boolean OR d.id IS NULL OR d.etag <> p.major::text)
ORDER BY p.id LIMIT sqlc.arg(lim);

-- name: IndexGonePages :many
-- Documents of space pages that are gone (deleted, or their space was).
SELECT d.ref FROM index_docs d
WHERE d.kind = 'page' AND NOT EXISTS (
    SELECT 1 FROM space_pages p WHERE p.id = d.ref::bigint AND p.pub_content IS NOT NULL AND p.deleted_at IS NULL);

-- name: IndexStaleRows :many
-- Table rows a reader can see that the index does not hold as they are
-- now (never indexed, or changed since: a row's etag is its version, its
-- approval and its table's columns, as tables.IndexedRow writes it);
-- every such row when every is set. A row that waits for its first
-- approval has no document and is not listed. In pages by id.
WITH sig AS (
    SELECT c.table_id, md5(string_agg(c.key || '=' || c.title || '=' || c.settings::text, ',' ORDER BY c.position, c.id)) AS sig
    FROM tbl_columns c GROUP BY c.table_id)
SELECT r.id FROM tbl_rows r
JOIN tbl_tables t ON t.id = r.table_id
LEFT JOIN sig ON sig.table_id = r.table_id
LEFT JOIN index_docs d ON d.kind = 'row' AND d.ref = r.id::text
WHERE r.id > sqlc.arg(after)
  AND (r.approval IS NULL OR r.approval = 'approved' OR r.approved_values IS NOT NULL OR NOT t.content_approval)
  AND (sqlc.arg(every)::boolean OR d.id IS NULL
       OR d.etag <> r.version::text || '.' || COALESCE(r.approval, '') || '.' || COALESCE(sig.sig, ''))
ORDER BY r.id LIMIT sqlc.arg(lim);

-- name: IndexGoneRows :many
-- Documents of table rows that are gone (deleted, or their table was).
SELECT d.ref FROM index_docs d
WHERE d.kind = 'row' AND NOT EXISTS (SELECT 1 FROM tbl_rows r WHERE r.id = d.ref::bigint);

-- name: IndexFilesOfType :many
-- Files of one type, in pages, for `hearth index queue --type` (a kind
-- of file the index has just learned to read, such as EPUB books, which
-- the feeds' cursors are past). A one-off from the command line, never
-- on a request's path.
SELECT id FROM fs_entries
WHERE NOT is_dir AND mime = sqlc.arg(mime) AND id > sqlc.arg(after)
ORDER BY id LIMIT sqlc.arg(lim);

-- Tidying search by meaning (internal/index tidy.go).

-- name: IndexTidyState :one
-- The one row, made on first use.
INSERT INTO index_tidy DEFAULT VALUES ON CONFLICT (id) DO UPDATE SET id = true RETURNING *;

-- name: WantIndexTidy :exec
INSERT INTO index_tidy (wanted_at) VALUES (now()) ON CONFLICT (id) DO UPDATE SET wanted_at = now();

-- name: StartIndexTidy :exec
UPDATE index_tidy SET collection = sqlc.arg(collection), next_point = NULL, removing = 0, started_at = now();

-- name: StepIndexTidy :exec
UPDATE index_tidy SET next_point = sqlc.arg(next_point)::text, removing = removing + sqlc.arg(removed)::bigint;

-- name: FinishIndexTidy :one
UPDATE index_tidy SET collection = '', next_point = NULL, removing = 0, finished_at = now(), removed = removing + sqlc.arg(removed)::bigint
RETURNING index_tidy.removed;

-- name: LastIndexDocID :one
-- The highest document id given out so far; ids are never given twice.
SELECT coalesce(pg_sequence_last_value(pg_get_serial_sequence('index_docs', 'id')::regclass), 0)::bigint;

-- name: IndexDocsGone :many
-- Which of these ids no document has.
SELECT x.id::bigint FROM unnest(sqlc.arg(ids)::bigint[]) AS x(id)
WHERE NOT EXISTS (SELECT 1 FROM index_docs d WHERE d.id = x.id);

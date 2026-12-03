-- Notes: search (SearchNotePages) in the heavy account, the header's
-- first page (8 and one more).
SELECT p.id, p.file_id, p.title, left(p.body, 300)::text AS snippet, p.updated_at
FROM note_pages p JOIN fs_entries e ON e.id = p.file_id
WHERE e.storage_key = ANY(ARRAY['home:1']) AND e.path LIKE 'Notebooks/%/%/%.md'
  AND (p.search @@ to_tsquery('simple', 'garden') OR p.title ILIKE '%' || 'garden' || '%')
ORDER BY ts_rank(p.search, to_tsquery('simple', 'garden')) DESC, p.updated_at DESC, p.id DESC LIMIT 9 OFFSET 0;

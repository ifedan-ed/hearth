-- Notes and Home: recent pages (RecentNotePages).
\set u random(1, 12)
SELECT p.id, p.file_id, p.title, left(p.body, 200)::text AS snippet, p.updated_at
FROM note_pages p JOIN fs_entries e ON e.id = p.file_id
WHERE e.storage_key = ANY(ARRAY['home:' || :u]) AND e.path LIKE 'Notebooks/%/%/%.md'
ORDER BY p.updated_at DESC LIMIT 10;

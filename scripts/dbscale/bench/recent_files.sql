-- Home and Files: recent files (RecentFiles) of an account and its shares.
\set u random(1, 200)
SELECT f.* FROM unnest(ARRAY['home:' || :u, 'home:1']) AS k(key)
CROSS JOIN LATERAL (SELECT * FROM fs_entries e WHERE e.storage_key = k.key AND NOT e.is_dir ORDER BY e.mtime DESC LIMIT 60) f
ORDER BY f.mtime DESC LIMIT 60;

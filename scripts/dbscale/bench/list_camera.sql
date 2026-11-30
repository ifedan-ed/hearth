-- Files: the heavy account's camera folder, 8,000 entries (ListChildren).
SELECT * FROM fs_entries WHERE parent_id = (SELECT id FROM fs_entries WHERE storage_key = 'home:1' AND path = 'Photos/Camera') ORDER BY name;

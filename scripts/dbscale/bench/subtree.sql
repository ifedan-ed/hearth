-- Files: a folder's subtree (what DeleteEntryTree, a move's check, the
-- scan and encryption walks read), a top folder of the heavy account.
SELECT id FROM fs_entries WHERE storage_key = 'home:1' AND (path = 'Documents' OR starts_with(path, 'Documents' || '/'));

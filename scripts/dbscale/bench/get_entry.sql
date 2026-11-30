-- Files: one entry by its path (GetEntry), every request's first read.
\set n random(1, 22000)
SELECT * FROM fs_entries WHERE storage_key = 'home:1' AND path = 'Photos/Camera/IMG_' || lpad((:n % 8000 + 1)::text, 5, '0') || '.jpg';

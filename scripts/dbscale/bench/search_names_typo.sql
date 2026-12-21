-- Files, after searching for "budegt" found no exact or partial names.
-- SearchSimilarNamesPage, first nine rows, the pattern set from typoPatterns.
SELECT e.* FROM fs_entries e
WHERE e.storage_key = ANY(ARRAY['home:1']) AND e.path <> ''
  AND lower(e.name) LIKE ANY(ARRAY[
      '%udegt%', '%b_udegt%', '%ubdegt%', '%bdegt%', '%b_degt%',
      '%bu_degt%', '%bduegt%', '%buegt%', '%bu_egt%', '%bud_egt%',
      '%buedgt%', '%budgt%', '%bud_gt%', '%bude_gt%', '%budget%',
      '%budet%', '%bude_t%', '%budeg_t%', '%budetg%', '%budeg%'])
  AND lower(e.name) NOT LIKE '%budegt%'
  AND EXISTS (SELECT 1 FROM (SELECT unnest(ARRAY['home:1']) AS k, unnest(ARRAY['']) AS r) m
              WHERE m.k = e.storage_key AND (m.r = '' OR e.path = m.r OR starts_with(e.path, m.r || '/')))
ORDER BY e.mtime DESC, e.id DESC LIMIT 9;

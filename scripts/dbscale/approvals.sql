-- On the test machine only, after spaces.sql.
--   docker exec -i CONTAINER psql -U hearth -d hearth -X -v ON_ERROR_STOP=1 < scripts/dbscale/approvals.sql
-- 200,000 requests across 200 people. Of those, 6,000 are pending,
-- 10,000 recently decided and the rest outside the 30-day window.
BEGIN;
WITH people AS (
    SELECT array_agg(id ORDER BY id) AS ids FROM users
), requests AS (
    SELECT l.space_id, m.library_id, m.file_id, g,
           ((m.file_id / 20 + m.file_id % 20 * 37 + g * 13) % 200)::int AS i,
           g = 10 AND m.approval = 'pending' AS pending
    FROM space_doc_meta m JOIN space_libraries l ON l.id = m.library_id
    JOIN spaces s ON s.id = l.space_id CROSS JOIN generate_series(1, 10) g
    WHERE s.slug = 'dbscale-approvals'
)
INSERT INTO space_approvals (space_id, target, purpose, target_id, container_id, title,
                             requested_by, approvers, mode, status, created_at, decided_at)
SELECT r.space_id, 'file', 'content', r.file_id, r.library_id, 'Document ' || r.file_id,
       -- Some are both requester and approver. Show the request once.
       CASE WHEN r.file_id % 20 IN (14, 15) THEN p.ids[1 + r.i] ELSE p.ids[1 + (r.i + 2) % 200] END,
       ARRAY[p.ids[1 + r.i], p.ids[1 + (r.i + 1) % 200]],
       CASE WHEN r.pending THEN 'all' ELSE 'any' END,
       CASE WHEN r.pending THEN 'pending' ELSE 'approved' END,
       d.created, CASE WHEN NOT r.pending THEN d.created + interval '1 hour' END
FROM requests r CROSS JOIN people p
CROSS JOIN LATERAL (
    SELECT now() - CASE WHEN r.pending THEN interval '45 days'
                        WHEN r.g = 9 AND r.file_id % 2 = 0 THEN interval '2 days'
                        ELSE (100 + r.g) * interval '1 day' END AS created
) d;

-- One approver has already voted on half the pending requests.
INSERT INTO space_approval_responses (approval_id, user_id, decision, at)
SELECT a.id, a.approvers[1], 'approved', a.created_at + interval '1 hour'
FROM space_approvals a JOIN spaces s ON s.id = a.space_id
WHERE s.slug = 'dbscale-approvals' AND (a.status <> 'pending' OR a.target_id % 2 = 0);
COMMIT;
ANALYZE space_approvals, space_approval_responses;

-- Apply migration 245 here in TestProbeApprovedSpaceFiles.
-- Newly submitted requests identify the revision they cover. Never
-- backfill production requests this way. The test owns its synthetic files.
UPDATE space_approvals a SET file_etag=e.etag
FROM fs_entries e, spaces s
WHERE a.target='file' AND a.status='pending' AND a.target_id=e.id
  AND a.space_id=s.id AND s.slug='dbscale-approvals';
ANALYZE space_approvals;

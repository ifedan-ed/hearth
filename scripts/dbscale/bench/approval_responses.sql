-- ApprovalResponsesFor on 200 requests after spaces.sql and approvals.sql.
\set n random(1, 900)
SELECT r.approval_id, r.decision, r.comment, r.at, COALESCE(NULLIF(u.display_name, ''), u.username)::text AS name
FROM space_approval_responses r JOIN users u ON u.id = r.user_id
WHERE r.approval_id = ANY(ARRAY(
    SELECT (SELECT min(id) FROM space_approvals) + :n + g * 997
    FROM generate_series(0, 199) g
)::bigint[])
ORDER BY r.approval_id, r.at, r.user_id;

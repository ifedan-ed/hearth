-- CountMyPendingApprovals after spaces.sql and approvals.sql.
\set u random(1, 200)
WITH scopes AS (
    SELECT array_agg(scope_id) FILTER (WHERE level >= 3) AS full_scopes,
           array_agg(scope_id) FILTER (WHERE level >= 2) AS edit_scopes,
           array_agg(scope_id) AS read_scopes
    FROM acl_grants WHERE kind = 'user' AND principal_id = :u::bigint
)
  SELECT count(*) FROM space_approvals a
JOIN LATERAL (
    SELECT t.scope_id, t.row_author, t.own_only, t.file_current, t.published
    FROM space_approval_targets t WHERE t.approval_id = a.id OFFSET 0
) v ON true CROSS JOIN scopes c
WHERE a.status = 'pending' AND v.file_current AND a.approvers @> ARRAY[:u::bigint]
  AND CASE
    WHEN v.scope_id = ANY(c.full_scopes) THEN true
    WHEN a.purpose <> 'signoff' THEN false
    WHEN v.own_only AND v.row_author IS DISTINCT FROM :u::bigint THEN false
    WHEN v.scope_id = ANY(c.edit_scopes) THEN true
    ELSE v.scope_id = ANY(c.read_scopes) AND (v.published OR v.row_author = :u::bigint)
END
  AND NOT EXISTS (SELECT 1 FROM space_approval_responses r WHERE r.approval_id = a.id AND r.user_id = :u::bigint);

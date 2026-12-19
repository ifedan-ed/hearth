-- MyApprovals after spaces.sql and approvals.sql.
\set u random(1, 200)
WITH scopes AS (
    SELECT array_agg(scope_id) FILTER (WHERE level >= 3) AS full_scopes,
           array_agg(scope_id) FILTER (WHERE level >= 2) AS edit_scopes,
           array_agg(scope_id) AS read_scopes
    FROM acl_grants WHERE kind = 'user' AND principal_id = :u::bigint
), wanted AS (
    SELECT id FROM space_approvals
    WHERE status = 'pending' AND approvers @> ARRAY[:u::bigint]
    UNION
    SELECT id FROM space_approvals
    WHERE status <> 'pending' AND created_at > now() - interval '30 days'
      AND approvers @> ARRAY[:u::bigint]
    UNION
    SELECT id FROM space_approvals
    WHERE requested_by IS NOT NULL AND requested_by = :u::bigint AND status = 'pending'
    UNION
    SELECT id FROM space_approvals
    WHERE requested_by IS NOT NULL AND requested_by = :u::bigint AND status <> 'pending'
      AND created_at > now() - interval '30 days'
)
  SELECT a.*, s.title AS space_title, s.slug AS space_slug,
       coalesce(v.file_current AND (a.purpose = 'signoff' OR v.scope_id = ANY(c.full_scopes)), false)::boolean AS can_decide,
       v.file_path::text AS file_path, v.file_name::text AS file_name,
       COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS requester,
       EXISTS (SELECT 1 FROM space_approval_responses r WHERE r.approval_id = a.id AND r.user_id = :u::bigint)::boolean AS answered
FROM wanted w JOIN space_approvals a ON a.id = w.id JOIN spaces s ON s.id = a.space_id LEFT JOIN users u ON u.id = a.requested_by
JOIN LATERAL (
    SELECT t.scope_id, t.row_author, t.own_only, t.file_current, t.published, t.file_path, t.file_name
    FROM space_approval_targets t WHERE t.approval_id = a.id OFFSET 0
) v ON true CROSS JOIN scopes c
WHERE (a.status <> 'pending' OR a.purpose <> 'signoff' OR v.file_current) AND CASE
    WHEN v.scope_id = ANY(c.full_scopes) THEN true
    WHEN a.purpose <> 'signoff' AND a.requested_by IS DISTINCT FROM :u::bigint THEN false
    WHEN v.own_only AND v.row_author IS DISTINCT FROM :u::bigint THEN false
    WHEN v.scope_id = ANY(c.edit_scopes) THEN true
    ELSE v.scope_id = ANY(c.read_scopes) AND (v.published OR v.row_author = :u::bigint)
END
ORDER BY (a.status = 'pending') DESC, a.id DESC LIMIT 200;

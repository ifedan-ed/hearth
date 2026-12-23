-- Signals: each person's faded counts (internal/signals; ranking reads
-- them in internal/index). The fade is the same expression everywhere:
-- weight * 2^(-(now - at) / half-life), with now and the half-life
-- (seconds) given by the caller, so tests can set the clock.

-- name: AddSignals :exec
-- A flush: every count gathered in memory, in one statement. An existing
-- row is first faded to now, then the new points are added. Rows of an
-- account deleted meanwhile are left out.
INSERT INTO signals (user_id, kind, ref, weight, at)
SELECT (sqlc.arg(users)::bigint[])[i], (sqlc.arg(kinds)::text[])[i], (sqlc.arg(refs)::text[])[i], (sqlc.arg(points)::real[])[i],
       sqlc.arg(now)::timestamptz
FROM generate_series(1, cardinality(sqlc.arg(users)::bigint[])) AS i
WHERE EXISTS (SELECT 1 FROM users WHERE id = (sqlc.arg(users)::bigint[])[i])
ON CONFLICT (user_id, kind, ref) DO UPDATE SET
    weight = signals.weight * power(2, -greatest(extract(epoch FROM (EXCLUDED.at - signals.at)), 0) / sqlc.arg(half_life)::float8) + EXCLUDED.weight,
    at = greatest(EXCLUDED.at, signals.at);

-- name: SignalsOf :many
-- One person's faded weights for these things and people (their own rows
-- only: user_id is the primary key's first column).
SELECT kind, ref, (weight * power(2, -greatest(extract(epoch FROM (sqlc.arg(now)::timestamptz - at)), 0) / sqlc.arg(half_life)::float8))::float8 AS faded
FROM signals
WHERE user_id = sqlc.arg(user_id) AND (
    (kind, ref) IN (SELECT (sqlc.arg(kinds)::text[])[i], (sqlc.arg(refs)::text[])[i]
                    FROM generate_series(1, cardinality(sqlc.arg(kinds)::text[])) AS i)
    OR (kind = 'person' AND ref = ANY(sqlc.arg(people)::text[])));

-- name: UsedLately :many
-- What a person used last of one kind, for their own lists of recent files.
SELECT ref, at FROM signals WHERE user_id = $1 AND kind = $2 ORDER BY at DESC LIMIT $3;

-- name: ClearSignals :exec
DELETE FROM signals WHERE user_id = $1;

-- name: ClearAllSignals :exec
DELETE FROM signals;

-- name: PruneSignals :execrows
-- Counts faded to almost nothing go, so the table holds what a person
-- works with now.
DELETE FROM signals
WHERE weight * power(2, -greatest(extract(epoch FROM (sqlc.arg(now)::timestamptz - at)), 0) / sqlc.arg(half_life)::float8) < sqlc.arg(floor)::float8;

-- name: IndexSignals :many
-- The ranking's one lookup (internal/index search.go): for the fused
-- candidates, the person's faded weight on each document itself (a Notes
-- page is counted as the file it is) and the highest among the people
-- the document names. Candidates with neither are not returned.
SELECT d.id,
    coalesce(s.weight * power(2, -greatest(extract(epoch FROM (sqlc.arg(now)::timestamptz - s.at)), 0) / sqlc.arg(half_life)::float8), 0)::float8 AS own,
    coalesce((SELECT max(p.weight * power(2, -greatest(extract(epoch FROM (sqlc.arg(now)::timestamptz - p.at)), 0) / sqlc.arg(half_life)::float8))
        FROM signals p WHERE p.user_id = sqlc.arg(user_id) AND p.kind = 'person' AND p.ref = ANY(d.people)), 0)::float8 AS people
FROM index_docs d
LEFT JOIN signals s ON s.user_id = sqlc.arg(user_id) AND s.ref = d.ref
    AND s.kind = CASE WHEN d.kind = 'note' THEN 'file' ELSE d.kind END
WHERE d.id = ANY(sqlc.arg(ids)::bigint[])
  AND (s.user_id IS NOT NULL OR EXISTS (SELECT 1 FROM signals p WHERE p.user_id = sqlc.arg(user_id) AND p.kind = 'person' AND p.ref = ANY(d.people)));

-- Search inside files: the word finder's ranking (internal/index
-- wordParts) over the heavy account's scope, two words. The fill's
-- vocabulary is small, so every part holds both: a worst case, not a
-- typical search.
WITH m AS (
  SELECT x.hash, x.n, sum(t.w) AS sc
  FROM unnest(ARRAY['budget', 'cardiolog'], ARRAY[1.0, 1.0]::float8[]) AS t (l, w)
  JOIN LATERAL (SELECT hash, n FROM index_parts WHERE tsv @@ quote_literal(t.l)::tsquery) x ON true
  GROUP BY x.hash, x.n),
c AS (
  SELECT d.id, d.kind, d.ref, m.hash, m.n, m.sc FROM m JOIN index_docs d ON d.hash = m.hash
  WHERE d.state = 'ready' AND d.scope = ANY(ARRAY['home:1'])
  ORDER BY m.sc DESC LIMIT 600),
q AS (SELECT 'budget | cardiolog'::tsquery AS tq)
SELECT c.id, c.kind, c.ref, c.n FROM c JOIN index_parts p ON p.hash = c.hash AND p.n = c.n, q
ORDER BY c.sc DESC, ts_rank(p.tsv, q.tq, 1) DESC, c.id, c.n LIMIT 60;

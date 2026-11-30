// Package lexbench compares word finders for the content index
// (docs/copilot-v2.md C1, "Word search: Postgres or Qdrant"): Postgres's
// built-in full text, ranked several ways, against Qdrant's BM25 (sparse
// vectors with its server-side BM25 and IDF), on the evaluation corpus's
// files and notes, cut into parts exactly as internal/index cuts them.
//
// It measures the finders alone: no permissions, no title finder, no
// meaning, the corpus's own text (what a perfect reader gets; scans
// left out, as they have no text until recognition). Each question's
// search words go to each finder; a document ranks by its best part;
// recall at 10 and MRR are scored as the evaluation scores them.
package lexbench

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/index"
	"hearth/internal/vectors"
	"hearth/scripts/copilot-eval/corpus"
	"hearth/scripts/copilot-eval/score"
)

// Finder is one way of ranking parts by words.
type Finder struct {
	Name string
	// rank returns document ids, best first.
	rank func(ctx context.Context, q string) ([]string, error)
}

// Row is one finder's scores in one category.
type Row struct {
	Finder, Category string
	Questions        int
	Recall10, MRR    float64
	MedianMs         float64
}

type part struct {
	doc  string
	n    int
	body string
}

// Run loads the corpus into pool (a schema of its own, dropped after) and
// a Qdrant collection of its own (dropped after), and scores every
// finder.
func Run(ctx context.Context, pool *pgxpool.Pool, qdrantURL, qdrantKey string, c *corpus.Corpus) ([]Row, int, error) {
	var parts []part
	docs := map[string]bool{}
	for _, d := range c.Docs {
		if (d.Kind != "file" && d.Kind != "note") || strings.HasPrefix(d.Format, "scan") {
			continue
		}
		docs[d.ID] = true
		for _, p := range index.Cut(d.Title + "\n\n" + d.Text) {
			parts = append(parts, part{doc: d.ID, n: p.N, body: p.Body})
		}
	}
	if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS lexbench_parts;
		CREATE TABLE lexbench_parts (doc text, n int, tsv tsvector)`); err != nil {
		return nil, 0, err
	}
	defer pool.Exec(context.Background(), `DROP TABLE IF EXISTS lexbench_parts`) //nolint:errcheck
	for start := 0; start < len(parts); start += 500 {
		batch := parts[start:min(start+500, len(parts))]
		ds, ns, bs := make([]string, len(batch)), make([]int32, len(batch)), make([]string, len(batch))
		for i, p := range batch {
			ds[i], ns[i], bs[i] = p.doc, int32(p.n), p.body
		}
		if _, err := pool.Exec(ctx, `INSERT INTO lexbench_parts SELECT d, n, to_tsvector('english', b)
			FROM unnest($1::text[], $2::int[], $3::text[]) AS x (d, n, b)`, ds, ns, bs); err != nil {
			return nil, 0, err
		}
	}
	if _, err := pool.Exec(ctx, `CREATE INDEX ON lexbench_parts USING gin (tsv); ANALYZE lexbench_parts`); err != nil {
		return nil, 0, err
	}

	b := make([]byte, 6)
	_, _ = rand.Read(b)
	vec := vectors.New(qdrantURL, qdrantKey, "lexbench_"+hex.EncodeToString(b))
	if _, err := vec.Do(ctx, "PUT", "", map[string]any{"sparse_vectors": map[string]any{"bm25": map[string]any{"modifier": "idf"}}}, nil); err != nil {
		return nil, 0, err
	}
	defer vec.Drop(context.Background()) //nolint:errcheck
	for start := 0; start < len(parts); start += 256 {
		batch := parts[start:min(start+256, len(parts))]
		ps := make([]map[string]any, len(batch))
		for i, p := range batch {
			ps[i] = map[string]any{"id": start + i + 1, "payload": map[string]any{"doc": p.doc},
				"vector": map[string]any{"bm25": map[string]any{"text": p.body, "model": "qdrant/bm25"}}}
		}
		if _, err := vec.Do(ctx, "PUT", "/points?wait=true", map[string]any{"points": ps}, nil); err != nil {
			return nil, 0, err
		}
	}

	orq := `replace(plainto_tsquery('english', $1)::text, ' & ', ' | ')::tsquery`
	pg := func(order string) func(ctx context.Context, q string) ([]string, error) {
		return func(ctx context.Context, q string) ([]string, error) {
			return docsOf(pool.Query(ctx, `WITH q AS (SELECT `+orq+` AS tq, plainto_tsquery('english', $1) AS aq)
				SELECT doc FROM lexbench_parts, q WHERE numnode(q.tq) > 0 AND tsv @@ q.tq ORDER BY `+order+` LIMIT 200`, q))
		}
	}
	finders := []Finder{
		{Name: "Postgres, any word, ts_rank (as built)", rank: pg(`ts_rank(tsv, q.tq, 1) DESC`)},
		{Name: "Postgres, any word, ts_rank_cd", rank: pg(`ts_rank_cd(tsv, q.tq, 1) DESC`)},
		{Name: "Postgres, all words first, then any", rank: pg(`(tsv @@ q.aq) DESC, ts_rank_cd(tsv, q.tq, 1) DESC`)},
		{Name: "Postgres, words weighted by rarity, ts_rank among equals", rank: func(ctx context.Context, q string) ([]string, error) {
			return docsOf(pool.Query(ctx, `WITH t AS (
					SELECT l, ln(1 + (SELECT count(*) FROM lexbench_parts)::float8 / greatest(1, (SELECT count(*) FROM lexbench_parts WHERE tsv @@ quote_literal(l)::tsquery))) AS w
					FROM unnest(tsvector_to_array(to_tsvector('english', $1))) AS l),
				q AS (SELECT array_to_string(ARRAY(SELECT quote_literal(l) FROM t), ' | ')::tsquery AS tq)
				SELECT doc FROM lexbench_parts, q WHERE tsv @@ q.tq
				ORDER BY (SELECT sum(w) FROM t WHERE tsv @@ quote_literal(t.l)::tsquery) DESC, ts_rank(tsv, q.tq, 1) DESC LIMIT 200`, q))
		}},
		{Name: "Qdrant BM25 (sparse, IDF)", rank: func(ctx context.Context, q string) ([]string, error) {
			var out struct {
				Result struct {
					Points []struct {
						Payload map[string]any `json:"payload"`
					} `json:"points"`
				} `json:"result"`
			}
			_, err := vec.Do(ctx, "POST", "/points/query", map[string]any{"query": map[string]any{"text": q, "model": "qdrant/bm25"},
				"using": "bm25", "limit": 200, "with_payload": true}, &out)
			ids := make([]string, 0, len(out.Result.Points))
			for _, p := range out.Result.Points {
				ids = append(ids, fmt.Sprint(p.Payload["doc"]))
			}
			return dedupe(ids), err
		}},
	}

	var rows []Row
	for _, f := range finders {
		byCat := map[string]*Row{}
		times := map[string][]float64{}
		for _, q := range c.Questions {
			if q.Category == "permission" || !slices.ContainsFunc(q.Gold, func(g string) bool { return docs[g] }) {
				continue
			}
			start := time.Now()
			ranked, err := f.rank(ctx, q.Query)
			if err != nil {
				return nil, 0, fmt.Errorf("%s: %w", f.Name, err)
			}
			ms := float64(time.Since(start).Microseconds()) / 1000
			rec, rr, _ := score.Retrieval(ranked, q.Gold)
			for _, cat := range []string{"all", q.Category} {
				r := byCat[cat]
				if r == nil {
					r = &Row{Finder: f.Name, Category: cat}
					byCat[cat] = r
				}
				r.Questions++
				r.Recall10 += rec
				r.MRR += rr
				times[cat] = append(times[cat], ms)
			}
		}
		for cat, r := range byCat {
			r.Recall10 /= float64(r.Questions)
			r.MRR /= float64(r.Questions)
			ts := times[cat]
			sort.Float64s(ts)
			r.MedianMs = ts[len(ts)/2]
			rows = append(rows, *r)
		}
	}
	return rows, len(parts), nil
}

func docsOf(rows pgx.Rows, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return dedupe(ids), err
}

// dedupe keeps each document at its first (best) place.
func dedupe(ids []string) []string {
	seen := map[string]bool{}
	out := ids[:0]
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// Table is the rows as Markdown, a row per finder, a column per
// category (recall at 10, then MRR).
func Table(rows []Row) string {
	cats := []string{"all", "name", "exact", "meaning", "multi", "long"}
	var finders []string
	cell := map[string]Row{}
	for _, r := range rows {
		if !slices.Contains(finders, r.Finder) {
			finders = append(finders, r.Finder)
		}
		cell[r.Finder+"|"+r.Category] = r
	}
	var b strings.Builder
	b.WriteString("| Finder | " + strings.Join(cats, " | ") + " | median ms |\n|" + strings.Repeat(" --- |", len(cats)+2) + "\n")
	for _, f := range finders {
		b.WriteString("| " + f)
		for _, c := range cats {
			r, ok := cell[f+"|"+c]
			if !ok {
				b.WriteString(" | ")
				continue
			}
			fmt.Fprintf(&b, " | %.2f / %.2f", r.Recall10, r.MRR)
		}
		fmt.Fprintf(&b, " | %.1f |\n", cell[f+"|all"].MedianMs)
	}
	return b.String()
}

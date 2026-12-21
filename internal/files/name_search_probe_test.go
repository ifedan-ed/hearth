//go:build dbprobe

package files

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// Time the SQL generated for the real pattern sets, including the longest
// search. Most files belong to other accounts, 30,000 to the one asking.
type searchProbe struct {
	*pgxpool.Pool
	sql  string
	args []any
}

func (p *searchProbe) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	p.sql, p.args = sql, args
	return p.Pool.Query(ctx, sql, args...)
}

func TestProbeFileNames(t *testing.T) {
	ctx := t.Context()
	pool, _ := testenv.FreshDatabase(t)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO users (username, display_name, password_hash, webauthn_handle)
		  SELECT 'user'||i, 'Reader '||i, 'x', sha256(('handle'||i)::bytea) FROM generate_series(1,200) i`,
		`INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, mtime, etag)
		  SELECT 'home:'||id, '', NULL, '', true, now(), md5(id::text) FROM users`,
		`WITH samples AS (SELECT i, (CASE WHEN i % 53 = 0 THEN 'Budget'
		  WHEN i % 47 = 0 THEN 'Quarterly' ELSE 'File' END)||'-'||i||'.txt' AS name
		  FROM generate_series(1,100000) i)
		  INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, mtime, etag)
		  SELECT r.storage_key, s.name, r.id, s.name, false, now()-s.i*interval '1 second', md5(s.i::text)
		  FROM samples s JOIN fs_entries r ON r.path='' AND r.storage_key=
		  'home:'||(CASE WHEN s.i<=30000 THEN 1 ELSE 2+s.i%199 END)::text`,
		"VACUUM (ANALYZE) fs_entries",
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	p := &searchProbe{Pool: pool}
	q := store.New(p)
	keys, roots := []string{"home:1"}, []string{""}
	for _, term := range []string{"budget", "quatrerly", "budegt", "missing", "abcdefghijklmnopqrstuvwx"} {
		rows, err := q.SearchNamesPage(ctx, store.SearchNamesPageParams{Keys: keys, Roots: roots, Name: term, Pattern: term, Lim: 9})
		if err != nil {
			t.Fatal(err)
		}
		p.measure(t, "literal "+term)
		if len(rows) > 0 {
			continue
		}
		matches, err := q.SearchSimilarNamesPage(ctx, store.SearchSimilarNamesPageParams{
			Keys: keys, Roots: roots, Name: term, Patterns: typoPatterns(term), Lim: 9,
		})
		if err != nil {
			t.Fatal(err)
		}
		if (len(matches) > 0) != (term == "quatrerly" || term == "budegt") {
			t.Errorf("%s returned %d results", term, len(matches))
		}
		p.measure(t, "typo "+term)
	}
}

func (p *searchProbe) measure(t *testing.T, label string) {
	t.Helper()
	ctx := t.Context()
	var samples []float64
	type result struct {
		Time float64        `json:"Execution Time"`
		Plan map[string]any `json:"Plan"`
	}
	var last result
	for range 15 {
		var raw []byte
		if err := p.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+p.sql, p.args...).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var plans []result
		if err := json.Unmarshal(raw, &plans); err != nil {
			t.Fatal(err)
		}
		last = plans[0]
		samples = append(samples, last.Time)
		if strings.Contains(string(raw), `"Node Type": "Seq Scan"`) {
			t.Errorf("%s did a sequential scan", label)
			break
		}
	}
	var indexes []string
	var walk func(map[string]any)
	walk = func(node map[string]any) {
		if index, ok := node["Index Name"].(string); ok {
			indexes = append(indexes, index)
		}
		children, _ := node["Plans"].([]any)
		for _, child := range children {
			walk(child.(map[string]any))
		}
	}
	walk(last.Plan)
	slices.Sort(samples)
	t.Logf("%s median %.3f ms, %v cached blocks, %v", label, samples[len(samples)/2], last.Plan["Shared Hit Blocks"], indexes)
}

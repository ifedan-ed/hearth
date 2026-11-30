// Package gen makes the generated tables that Tables' speed budgets are
// measured on (docs/plans/phase-8a.md, "Speed budgets"): twenty columns of
// every common kind and any number of rows, the same bytes every time for
// the same seed, so a figure measured today can be measured again on the
// same data after a change.
//
// The rows are written straight into the engine's table with COPY: the
// API's own path for adding rows is measured on its own, and making
// 200,000 rows through it would only slow the set-up. Every value is one
// the engine's checker accepts for its column, so reading the rows back
// through the engine is the real reading path.
package gen

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Version changes whenever the generator would make other bytes for the
// same seed; recorded figures name the version they were measured on.
const Version = 1

// Column is one generated column as the engine's column API takes it.
type Column struct {
	Key      string         `json:"key"`
	Title    string         `json:"title"`
	Kind     string         `json:"kind"`
	Settings map[string]any `json:"settings,omitempty"`
}

var (
	statuses   = []string{"Not started", "In progress", "Blocked", "Done"}
	priorities = []string{"High", "Normal", "Low"}
	tags       = []string{"red", "green", "blue", "amber", "violet"}
	regions    = []string{"North", "South", "East", "West", "Central", "Coast", "Hills", "Islands"}
	words      = []string{"alpha", "bridge", "cedar", "delta", "ember", "falcon", "garnet", "harbor", "indigo", "juniper",
		"kestrel", "lumen", "meadow", "nectar", "orbit", "pine", "quartz", "river", "sable", "tundra"}
	names = []string{"Ada Obi", "Bola Ade", "Chen Wu", "Dara Lee", "Eko Nna", "Femi Ojo", "Gina Rossi", "Hana Sato"}
)

// Columns are the twenty columns, in order. Their keys are what the column
// API makes from their titles, so the title column ("title") is the one
// every list already has and is not made again.
func Columns() []Column {
	cats := make([]string, 20)
	for i := range cats {
		cats[i] = fmt.Sprintf("Category %02d", i+1)
	}
	two := 2
	return []Column{
		{Key: "title", Title: "Title", Kind: "text"},
		{Key: "status", Title: "Status", Kind: "choice", Settings: map[string]any{"choices": statuses}},
		{Key: "priority", Title: "Priority", Kind: "choice", Settings: map[string]any{"choices": priorities}},
		{Key: "owner", Title: "Owner", Kind: "person"},
		{Key: "due", Title: "Due", Kind: "date"},
		{Key: "amount", Title: "Amount", Kind: "currency", Settings: map[string]any{"currency": "EUR"}},
		{Key: "quantity", Title: "Quantity", Kind: "number"},
		{Key: "done", Title: "Done", Kind: "boolean"},
		{Key: "tags", Title: "Tags", Kind: "multichoice", Settings: map[string]any{"choices": tags}},
		{Key: "email", Title: "Email", Kind: "email"},
		{Key: "phone", Title: "Phone", Kind: "phone"},
		{Key: "website", Title: "Website", Kind: "url"},
		{Key: "rating", Title: "Rating", Kind: "rating"},
		{Key: "notes", Title: "Notes", Kind: "note"},
		{Key: "region", Title: "Region", Kind: "choice", Settings: map[string]any{"choices": regions}},
		{Key: "code", Title: "Code", Kind: "text"},
		{Key: "score", Title: "Score", Kind: "number", Settings: map[string]any{"decimals": two}},
		{Key: "start", Title: "Start", Kind: "datetime"},
		{Key: "category", Title: "Category", Kind: "choice", Settings: map[string]any{"choices": cats}},
		{Key: "contact", Title: "Contact", Kind: "text"},
	}
}

// Rows makes n rows' values for seed, calling each with the row's number
// (from 1) and its values. people are the accounts the person column
// picks from (at least one).
func Rows(seed uint64, n int, people []int64, each func(i int, data map[string]any) error) error {
	r := rand.New(rand.NewPCG(seed, Version))
	pick := func(s []string) string { return s[r.IntN(len(s))] }
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 1; i <= n; i++ {
		d := map[string]any{
			"title":    fmt.Sprintf("Row %06d %s %s", i, pick(words), pick(words)),
			"status":   pick(statuses),
			"priority": pick(priorities),
			"owner":    people[r.IntN(len(people))],
			"due":      base.AddDate(0, 0, r.IntN(730)).Format("2006-01-02"),
			"amount":   float64(r.IntN(10_000_000)) / 100,
			"quantity": float64(r.IntN(1000)),
			"done":     r.IntN(4) == 0,
			"email":    fmt.Sprintf("%s%d@example.com", pick(words), i),
			"phone":    "+234 80" + strconv.Itoa(10_000_000+r.IntN(89_999_999)),
			"website":  "https://" + pick(words) + ".example.org/" + strconv.Itoa(i),
			"rating":   float64(1 + r.IntN(5)),
			"region":   pick(regions),
			"code":     fmt.Sprintf("%c%c-%04d", 'A'+r.IntN(26), 'A'+r.IntN(26), r.IntN(10000)),
			"score":    float64(r.IntN(100_000)) / 100,
			"start":    base.Add(time.Duration(r.IntN(730*24)) * time.Hour).Format(time.RFC3339),
			"category": fmt.Sprintf("Category %02d", 1+r.IntN(20)),
			"contact":  pick(names),
		}
		var t []string
		for _, tag := range tags {
			if r.IntN(3) == 0 {
				t = append(t, tag)
			}
		}
		if t != nil {
			d["tags"] = t
		}
		if r.IntN(3) == 0 {
			d["notes"] = pick(words) + " " + pick(words) + " " + pick(words) + ", " + pick(words) + " " + pick(words) + "."
		}
		if err := each(i, d); err != nil {
			return err
		}
	}
	return nil
}

// Hash is the digest of n rows for seed: two runs of one Version agree.
func Hash(seed uint64, n int, people []int64) string {
	h := sha256.New()
	_ = Rows(seed, n, people, func(_ int, d map[string]any) error {
		b, _ := json.Marshal(d) // map keys are sorted: stable bytes
		h.Write(b)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))
}

// RowsTable is the engine's table of rows, and its column naming the
// table the rows belong to.
const (
	RowsTable  = "tbl_rows"
	RowsParent = "table_id"
)

// Load writes n rows for seed into the table tableID, made by and last
// changed by the first of people, with COPY, and counts them on the table
// (tbl_tables.row_count, which the engine keeps on every write).
func Load(ctx context.Context, pool *pgxpool.Pool, tableID int64, seed uint64, n int, people []int64) error {
	var rows [][]any
	if err := Rows(seed, n, people, func(_ int, d map[string]any) error {
		b, err := json.Marshal(d)
		if err != nil {
			return err
		}
		rows = append(rows, []any{tableID, b, people[0], people[0]})
		return nil
	}); err != nil {
		return err
	}
	_, err := pool.CopyFrom(ctx, pgx.Identifier{RowsTable}, []string{RowsParent, "data", "created_by", "modified_by"}, pgx.CopyFromRows(rows))
	if err != nil {
		return err
	}
	if _, err := pool.Exec(ctx, "UPDATE tbl_tables SET row_count = row_count + $2 WHERE id = $1", tableID, n); err != nil {
		return err
	}
	_, err = pool.Exec(ctx, "ANALYZE "+RowsTable)
	return err
}

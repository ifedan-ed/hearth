package tables

import (
	"context"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/sync/errgroup"

	"hearth/internal/acl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables/cols"
)

// The summary row under a view (count, sum, average, least, most, filled
// per column) and the counts of its groups: one statement each, over the
// same rows a window of the view reads, never on a window's path (the
// grid asks for it beside its first window).

// Summary is a view's summary row and group counts.
type Summary struct {
	// Total is how many rows the view holds.
	Total int64 `json:"total"`
	// Values: column key -> its summary (a number, or text for the least
	// and most of text and dates; null when there is nothing to sum).
	Values map[string]any `json:"values"`
	// Groups are the view's groups in its order, with their counts.
	Groups []GroupTotal `json:"groups"`
}

// GroupTotal is one group of a grouped view: its value as text (null for
// empty) and how many rows it holds.
type GroupTotal struct {
	Value *string `json:"value"`
	Count int64   `json:"count"`
}

// maxGroups bounds the groups counted (a group on a column of unique
// values is not a grouping anyone reads).
const maxGroups = 1000

// Summary is the summary row and group counts of a view (Query picks it,
// its filters and search; Summaries, when set, replaces the view's choice
// of summaries).
func (s *Service) Summary(ctx context.Context, open Open, rq Query, summaries map[string]string) (Summary, error) {
	q := store.New(s.pool)
	t, a, err := open(ctx, q)
	if err != nil {
		return Summary{}, err
	}
	if err := acl.Need(a.Level, acl.Read); err != nil {
		return Summary{}, err
	}
	have, err := Columns(ctx, q, t.ID)
	if err != nil {
		return Summary{}, err
	}
	views, err := Views(ctx, q, t.ID, a.Actor.ID)
	if err != nil {
		return Summary{}, err
	}
	sp := spec{q: rq.Q, where: Where{Match: "all"}}
	group := ""
	if v := pickView(views, rq.ViewID); v != nil {
		sp.where, group = v.Where, v.GroupBy
		if summaries == nil {
			summaries = v.Settings.Summary
		}
	}
	if rq.Where != nil {
		sp.where = *rq.Where
	}
	if rq.Group != nil {
		group = *rq.Group
	}
	byKey := make(map[string]cols.Column, len(have))
	for _, c := range have {
		byKey[c.Key] = c
	}
	var args sqlArgs
	where, ok, err := conditions(&args, t, a, byKey, sp)
	if err != nil {
		return Summary{}, err
	}
	out := Summary{Values: map[string]any{}, Groups: []GroupTotal{}}
	if !ok {
		return out, nil
	}
	cond := strings.Join(where, " AND ")
	from := rowsFrom(&args, t, a)

	// The summary row: count(*) and one aggregate per column asked for.
	sumArgs := append(sqlArgs{}, args...)
	picks := []string{"count(*)::numeric"}
	var keys []string
	for key, fn := range summaries {
		expr, ok := aggregate(&sumArgs, key, fn, byKey)
		if !ok {
			continue
		}
		picks = append(picks, expr)
		keys = append(keys, key)
	}
	sumSQL := "SELECT " + strings.Join(picks, ", ") + " FROM " + from + " WHERE " + cond

	var g errgroup.Group
	g.Go(func() error {
		vals := make([]any, len(picks))
		ptrs := make([]any, len(picks))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := s.pool.QueryRow(ctx, sumSQL, sumArgs...).Scan(ptrs...); err != nil {
			return err
		}
		out.Total = int64(number(vals[0]))
		for i, k := range keys {
			out.Values[k] = plain(vals[i+1])
		}
		return nil
	})
	if group != "" {
		grpArgs := append(sqlArgs{}, args...)
		// Grouped as a window sorts (text without regard to case), named
		// by a value as written.
		key, typ, ok := sortSQL(&grpArgs, group, byKey)
		if !ok {
			return Summary{}, fault.Invalid("view_group", "Cannot group on "+group)
		}
		label := key
		if inner, found := strings.CutPrefix(key, "lower("); found {
			label = strings.TrimSuffix(inner, ")")
		}
		pick := "min((" + label + ")::text)"
		if typ == "timestamptz" {
			pick = instant("min(" + key + ")")
		}
		grpSQL := "SELECT " + pick + ", count(*) FROM " + from + " WHERE " + cond +
			" GROUP BY " + key + " ORDER BY " + key + " ASC NULLS LAST LIMIT " + itoa(maxGroups)
		g.Go(func() error {
			rows, err := s.pool.Query(ctx, grpSQL, grpArgs...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var gc GroupTotal
				if err := rows.Scan(&gc.Value, &gc.Count); err != nil {
					return err
				}
				out.Groups = append(out.Groups, gc)
			}
			return rows.Err()
		})
	}
	return out, g.Wait()
}

// aggregate is one summary as SQL: filled counts the values present;
// sum and average take numbers; least and most compare numbers as
// numbers and other values as they sort.
func aggregate(args *sqlArgs, key, fn string, byKey map[string]cols.Column) (string, bool) {
	// An argument columnExpr added is taken back where its expression is not
	// used (Postgres refuses a parameter that nothing uses).
	mark := len(*args)
	expr, kind, ok := columnExpr(args, key, byKey)
	if !ok {
		return "", false
	}
	numeric := kind == "number" || kind == "currency" || kind == "rating"
	switch fn {
	case "filled":
		return "count(" + expr + ")::numeric", true
	case "count":
		*args = (*args)[:mark]
		return "count(*)::numeric", true
	case "sum", "avg":
		if !numeric {
			break
		}
		return fn + "(" + expr + ")", true
	case "min", "max":
		if numeric {
			return fn + "(" + expr + ")", true
		}
		if expr == "created_at" || expr == "modified_at" {
			return instant(fn + "(" + expr + ")"), true
		}
		return fn + "((" + expr + ")::text)", true
	}
	*args = (*args)[:mark]
	return "", false
}

// instant is a time as every browser reads it, not as Postgres writes it.
func instant(expr string) string {
	return "to_char(" + expr + " AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS\"Z\"')"
}

// plain is an aggregate as JSON gives it: a number, a text, or null.
func plain(v any) any {
	switch x := v.(type) {
	case pgtype.Numeric:
		f, err := x.Float64Value()
		if err != nil || !f.Valid {
			return nil
		}
		return f.Float64
	case string:
		return x
	}
	return nil
}

func number(v any) float64 {
	f, _ := plain(v).(float64)
	return f
}

func itoa(n int) string { return strconv.Itoa(n) }

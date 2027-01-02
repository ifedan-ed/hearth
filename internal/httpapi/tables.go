package httpapi

// Tables (phase 8a) as the web app uses them; internal/tables holds every
// rule. A table is reached by id whether it is a person's (its own
// sharing) or a space's list (Spaces' rules), so the one grid serves both.
// Operations are for browsers (Browser), as Spaces'.

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/acl"
	"hearth/internal/fault"
	"hearth/internal/tables"
	"hearth/internal/tables/cols"
	"hearth/internal/users"
)

func tableActor(p *Principal) tables.Actor {
	name := p.User.DisplayName
	if name == "" {
		name = p.User.Username
	}
	return tables.Actor{ID: p.User.ID, Name: name, Guest: p.User.Kind == users.KindGuest}
}

type tablePath struct {
	ID int64 `path:"id"`
}

type tableEditInput struct {
	ID   int64 `path:"id"`
	Body tables.TableEdit
}

// rowsQuery picks a window of rows. where, sort and group, as JSON,
// replace the view's: the grid shows a filter or sort at once and saves
// it into a view only when asked.
type rowsQuery struct {
	ID     int64  `path:"id"`
	View   int64  `query:"view"`
	Q      string `query:"q" maxLength:"200"`
	Offset int    `query:"offset" minimum:"0" maximum:"10000000"`
	After  string `query:"after" maxLength:"4000" doc:"A window's next: the window after it"`
	Limit  int    `query:"limit" minimum:"0" maximum:"500"`
	Where  string `query:"where" maxLength:"8000" doc:"A Where as JSON, in place of the view's filters"`
	Sort   string `query:"sort" maxLength:"1000" doc:"Sorts as JSON, in place of the view's"`
	Group  string `query:"group" maxLength:"60" doc:"A column key to group by, in place of the view's (\"-\" for none)"`
}

// query reads the window's choices, refusing JSON that is not a Where or
// a list of sorts.
func (in rowsQuery) query() (tables.Query, error) {
	q := tables.Query{ViewID: in.View, Q: in.Q, Offset: in.Offset, After: in.After, Limit: in.Limit}
	if in.Where != "" {
		var w tables.Where
		if err := json.Unmarshal([]byte(in.Where), &w); err != nil || (w.Match != "all" && w.Match != "any") {
			return q, fault.Invalid("view_filter", "Not a set of filters")
		}
		q.Where = &w
	}
	if in.Sort != "" {
		var s []cols.Sort
		if err := json.Unmarshal([]byte(in.Sort), &s); err != nil || len(s) > 5 {
			return q, fault.Invalid("view_sort", "Not a sort")
		}
		q.Sort = s
	}
	if in.Group != "" {
		g := in.Group
		if g == "-" {
			g = ""
		}
		q.Group = &g
	}
	return q, nil
}

// exportQuery is a view's rows as a file: the window query's choices
// (the view, a search, unsaved filters, sorts and grouping), the columns
// shown (keys, comma-separated; the view's when empty), the format and
// the reader's time zone for times.
type exportQuery struct {
	ID      int64  `path:"id"`
	View    int64  `query:"view"`
	Q       string `query:"q" maxLength:"200"`
	Where   string `query:"where" maxLength:"8000" doc:"A Where as JSON, in place of the view's filters"`
	Sort    string `query:"sort" maxLength:"1000" doc:"Sorts as JSON, in place of the view's"`
	Group   string `query:"group" maxLength:"60" doc:"A column key to group by, in place of the view's (\"-\" for none)"`
	Columns string `query:"columns" maxLength:"4000" doc:"The column keys in order, comma-separated; the view's when empty"`
	Format  string `query:"format" enum:"csv,xlsx" default:"csv"`
	TZ      string `query:"tz" maxLength:"64" doc:"An IANA time zone for times (UTC when empty)"`
}

type summaryQuery struct {
	ID      int64  `path:"id"`
	View    int64  `query:"view"`
	Q       string `query:"q" maxLength:"200"`
	Where   string `query:"where" maxLength:"8000" doc:"A Where as JSON, in place of the view's filters"`
	Group   string `query:"group" maxLength:"60" doc:"A column key to group by, in place of the view's (\"-\" for none)"`
	Summary string `query:"summary" maxLength:"4000" doc:"Column key -> count, sum, avg, min, max or filled, as JSON, in place of the view's"`
}

type rowsAddInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Rows []map[string]any `json:"rows" minItems:"1" maxItems:"1000"`
	}
}

type rowsChangeInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Changes []tables.RowChange `json:"changes" minItems:"1" maxItems:"1000"`
	}
}

type rowsDeleteInput struct {
	ID   int64 `path:"id"`
	Body struct {
		IDs []int64 `json:"ids" minItems:"1" maxItems:"1000"`
	}
}

type rowPath struct {
	ID  int64 `path:"id"`
	Row int64 `path:"row"`
}

type tableColumnInput struct {
	ID   int64 `path:"id"`
	Body tables.TableColumn
}

type tableColumnEditInput struct {
	ID   int64 `path:"id"`
	Col  int64 `path:"col"`
	Body tables.ColumnEdit
}

type tableColPath struct {
	ID  int64 `path:"id"`
	Col int64 `path:"col"`
}

type tableViewInput struct {
	ID   int64 `path:"id"`
	Body tables.TableViewEdit
}

type tableViewEditInput struct {
	ID   int64 `path:"id"`
	View int64 `path:"view"`
	Body tables.TableViewEdit
}

type tableViewPath struct {
	ID   int64 `path:"id"`
	View int64 `path:"view"`
}

type tableGrants struct {
	Grants []acl.Grant `json:"grants" maxItems:"200"`
}

type tableGrantsInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Grants []acl.Grant `json:"grants" maxItems:"200"`
		Before []acl.Grant `json:"before,omitempty" maxItems:"200" doc:"The grants shown before the change: what others changed since is then kept. Without them, grants replaces the whole list"`
	}
}

func (s *Server) registerTables() {
	tags := []string{"Tables"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Tags: tags, Summary: summary}
	}
	// A paste of 1,000 rows across many columns.
	pasted := func(o huma.Operation) huma.Operation { o.MaxBodyBytes = 16 << 20; return o }
	created := func(o huma.Operation) huma.Operation { o.DefaultStatus = 201; return o }
	who := func(ctx context.Context) tables.Actor { return tableActor(principal(ctx)) }
	open := func(ctx context.Context, id int64) tables.Open { return s.tables.Open(who(ctx), id) }

	// ---------------------------------------------------------- tables --
	register(s, op("tables", http.MethodGet, "/tables", "The tables one reaches: one's own and those shared with one"), Browser,
		func(ctx context.Context, _ *empty) (*body[struct {
			Tables []tables.Table `json:"tables"`
		}], error) {
			list, err := s.tables.Mine(ctx, who(ctx))
			return out(struct {
				Tables []tables.Table `json:"tables"`
			}{list}, err)
		})
	register(s, created(op("table-create", http.MethodPost, "/tables", "Make a table (members)")), Browser,
		func(ctx context.Context, in *struct{ Body tables.TableEdit }) (*body[tables.Table], error) {
			return out(s.tables.Create(ctx, who(ctx), in.Body))
		})
	register(s, op("table", http.MethodGet, "/tables/{id}", "A table's settings"), Browser,
		func(ctx context.Context, in *tablePath) (*body[tables.Table], error) {
			return out(s.tables.Get(ctx, open(ctx, in.ID)))
		})
	register(s, op("table-update", http.MethodPut, "/tables/{id}", "Change a table's settings (full control)"), Browser,
		func(ctx context.Context, in *tableEditInput) (*body[tables.Table], error) {
			return out(s.tables.Change(ctx, open(ctx, in.ID), in.Body))
		})
	register(s, op("table-delete", http.MethodDelete, "/tables/{id}", "Delete a table and its rows (full control)"), Browser,
		func(ctx context.Context, in *tablePath) (*empty, error) {
			return &empty{}, s.tables.Delete(ctx, open(ctx, in.ID))
		})

	// ------------------------------------------------------------ rows --
	register(s, op("table-rows", http.MethodGet, "/tables/{id}/rows", "A table through a view: its columns, views and a window of rows"), Browser,
		func(ctx context.Context, in *rowsQuery) (*body[tables.RowsPage], error) {
			q, err := in.query()
			if err != nil {
				return nil, err
			}
			return out(s.tables.Rows(ctx, open(ctx, in.ID), q))
		})
	exportOp := op("table-export", http.MethodGet, "/tables/{id}/export", "A view's rows as a CSV or Excel file, streamed")
	exportOp.Responses = map[string]*huma.Response{"200": {Description: "The file", Content: map[string]*huma.MediaType{
		"text/csv": {}, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": {}}}}
	register(s, exportOp, Browser,
		func(ctx context.Context, in *exportQuery) (*huma.StreamResponse, error) {
			q, err := rowsQuery{ID: in.ID, View: in.View, Q: in.Q, Where: in.Where, Sort: in.Sort, Group: in.Group}.query()
			if err != nil {
				return nil, err
			}
			loc, err := time.LoadLocation(in.TZ)
			if err != nil || in.TZ == "" {
				loc = time.UTC
			}
			var keys []string
			if in.Columns != "" {
				keys = strings.Split(in.Columns, ",")
			}
			e, err := s.tables.NewExport(ctx, open(ctx, in.ID), q, keys)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				name, kind := e.Title+".csv", "text/csv; charset=utf-8"
				if in.Format == "xlsx" {
					name, kind = e.Title+".xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
				}
				hctx.SetHeader("Content-Type", kind)
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", name))
				hctx.SetHeader("Cache-Control", "no-store")
				hctx.SetStatus(http.StatusOK)
				// The status is sent: a failure from here on can only cut
				// the connection, which the browser shows as a failed download.
				var werr error
				if in.Format == "xlsx" {
					werr = e.XLSX(ctx, hctx.BodyWriter(), loc)
				} else {
					werr = e.CSV(ctx, hctx.BodyWriter(), loc)
				}
				if werr != nil {
					if ctx.Err() == nil {
						slog.ErrorContext(ctx, "table export cut short", "table", in.ID, "err", werr)
					}
					panic(http.ErrAbortHandler)
				}
			}}, nil
		})
	register(s, op("table-summary", http.MethodGet, "/tables/{id}/summary", "A view's summary row and group counts"), Browser,
		func(ctx context.Context, in *summaryQuery) (*body[tables.Summary], error) {
			q, err := rowsQuery{ID: in.ID, View: in.View, Q: in.Q, Where: in.Where, Group: in.Group}.query()
			if err != nil {
				return nil, err
			}
			var sums map[string]string
			if in.Summary != "" {
				if err := json.Unmarshal([]byte(in.Summary), &sums); err != nil {
					return nil, fault.Invalid("view_summary", "Not a set of summaries")
				}
			}
			return out(s.tables.Summary(ctx, open(ctx, in.ID), q, sums))
		})
	type rowsOut = struct {
		Rows []tables.Row `json:"rows"`
	}
	register(s, pasted(created(op("table-rows-add", http.MethodPost, "/tables/{id}/rows", "Add rows (editors): one, or a paste of up to 1,000"))), Browser,
		func(ctx context.Context, in *rowsAddInput) (*body[rowsOut], error) {
			rows, err := s.tables.AddRows(ctx, open(ctx, in.ID), in.Body.Rows)
			return out(rowsOut{rows}, err)
		})
	register(s, pasted(op("table-rows-change", http.MethodPatch, "/tables/{id}/rows", "Change cells of rows, each over the version read")), Browser,
		func(ctx context.Context, in *rowsChangeInput) (*body[rowsOut], error) {
			rows, err := s.tables.ChangeRows(ctx, open(ctx, in.ID), in.Body.Changes)
			return out(rowsOut{rows}, err)
		})
	register(s, op("table-rows-delete", http.MethodPost, "/tables/{id}/rows/delete", "Delete rows"), Browser,
		func(ctx context.Context, in *rowsDeleteInput) (*empty, error) {
			return &empty{}, s.tables.DeleteRows(ctx, open(ctx, in.ID), in.Body.IDs)
		})
	register(s, op("table-row", http.MethodGet, "/tables/{id}/rows/{row}", "One row"), Browser,
		func(ctx context.Context, in *rowPath) (*body[tables.Row], error) {
			return out(s.tables.Row(ctx, open(ctx, in.ID), in.Row))
		})
	register(s, op("table-row-versions", http.MethodGet, "/tables/{id}/rows/{row}/versions", "A row's earlier versions (editors)"), Browser,
		func(ctx context.Context, in *rowPath) (*body[struct {
			Versions []tables.RowVersion `json:"versions"`
		}], error) {
			v, err := s.tables.RowVersions(ctx, open(ctx, in.ID), in.Row)
			return out(struct {
				Versions []tables.RowVersion `json:"versions"`
			}{v}, err)
		})

	register(s, op("table-watch", http.MethodPost, "/tables/{id}/watch", "Hear of changes to a table's rows and columns while it is shown (again every minute)"), Browser,
		func(ctx context.Context, in *tablePath) (*empty, error) {
			session := ""
			if p := principal(ctx); p.Session != nil {
				session = p.Session.ID
			}
			return &empty{}, s.tables.Watch(ctx, open(ctx, in.ID), session)
		})

	// -------------------------------------------------- columns, views --
	register(s, created(op("table-column-create", http.MethodPost, "/tables/{id}/columns", "Add a column (full control)")), Browser,
		func(ctx context.Context, in *tableColumnInput) (*body[cols.Column], error) {
			return out(s.tables.AddColumn(ctx, open(ctx, in.ID), in.Body))
		})
	register(s, op("table-column-update", http.MethodPut, "/tables/{id}/columns/{col}", "Change a column (full control)"), Browser,
		func(ctx context.Context, in *tableColumnEditInput) (*body[cols.Column], error) {
			return out(s.tables.ChangeColumn(ctx, open(ctx, in.ID), in.Col, in.Body))
		})
	register(s, op("table-column-delete", http.MethodDelete, "/tables/{id}/columns/{col}", "Remove a column and its values (full control)"), Browser,
		func(ctx context.Context, in *tableColPath) (*empty, error) {
			return &empty{}, s.tables.DeleteColumn(ctx, open(ctx, in.ID), in.Col)
		})
	register(s, created(op("table-view-create", http.MethodPost, "/tables/{id}/views", "Make a view: everyone's (full control) or one's own")), Browser,
		func(ctx context.Context, in *tableViewInput) (*body[tables.TableView], error) {
			return out(s.tables.SaveView(ctx, open(ctx, in.ID), 0, in.Body))
		})
	register(s, op("table-view-update", http.MethodPut, "/tables/{id}/views/{view}", "Change a view"), Browser,
		func(ctx context.Context, in *tableViewEditInput) (*body[tables.TableView], error) {
			return out(s.tables.SaveView(ctx, open(ctx, in.ID), in.View, in.Body))
		})
	register(s, op("table-view-delete", http.MethodDelete, "/tables/{id}/views/{view}", "Delete a view"), Browser,
		func(ctx context.Context, in *tableViewPath) (*empty, error) {
			return &empty{}, s.tables.DeleteView(ctx, open(ctx, in.ID), in.View)
		})

	// ------------------------------------------------------ sharing --
	register(s, op("table-permissions", http.MethodGet, "/tables/{id}/permissions", "Who reaches a person's table (full control)"), Browser,
		func(ctx context.Context, in *tablePath) (*body[tableGrants], error) {
			g, err := s.tables.Grants(ctx, open(ctx, in.ID))
			return out(tableGrants{g}, err)
		})
	register(s, op("table-permissions-set", http.MethodPut, "/tables/{id}/permissions", "Change who reaches a person's table (full control)"), Browser,
		func(ctx context.Context, in *tableGrantsInput) (*body[tableGrants], error) {
			if err := s.tables.ChangeGrants(ctx, open(ctx, in.ID), in.Body.Before, in.Body.Grants); err != nil {
				return nil, err
			}
			g, err := s.tables.Grants(ctx, open(ctx, in.ID))
			return out(tableGrants{g}, err)
		})
}

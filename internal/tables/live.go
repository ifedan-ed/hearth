package tables

import (
	"context"
	"log/slog"
	"strconv"

	"hearth/internal/acl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Tables shown live: a tab showing a table (the Tables app, a space's
// list) says so every minute (Watch), and every change to the table's
// rows or columns, from anyone (a form's answer, another person's edit,
// an import), tells those tabs (events.Hub's watchers: only the tabs
// showing it, not everyone who could read it). The event names the table
// only; the tab reads what changed through the API, with its own rights.

// LiveEvent is the event stream's type for a table changed:
// {"table": id, "gone": true when it was deleted}.
const LiveEvent = "tables"

// Watchers is the event hub's watching (events.Hub).
type Watchers interface {
	Watch(ctx context.Context, topic string, userID int64, session string) error
	PublishWatchers(ctx context.Context, topic, typ string, data any) error
}

// SetWatchers gives the engine the hub that tells tabs of changes.
func (s *Service) SetWatchers(w Watchers) { s.watchers = w }

func watchTopic(table int64) string { return "table:" + strconv.FormatInt(table, 10) }

// Watch marks a tab (its session) as showing a table it may read, for
// events.WatchFor.
func (s *Service) Watch(ctx context.Context, open Open, session string) error {
	q := store.New(s.pool)
	t, a, err := open(ctx, q)
	if err != nil {
		return err
	}
	if a.Level == acl.None {
		some := false
		if len(a.RowScopes) > 0 {
			if some, err = q.TableHasRowInScopes(ctx, store.TableHasRowInScopesParams{TableID: t.ID, Scopes: a.RowScopes}); err != nil {
				return err
			}
		}
		if !some {
			return fault.NotFound
		}
	}
	if s.watchers == nil || session == "" {
		return nil
	}
	return s.watchers.Watch(ctx, watchTopic(t.ID), a.Actor.ID, session)
}

// tellWatchers tells the tabs showing c's table, after the change has
// committed, without holding up the write (a hook must only take a
// note): best effort, as a tab that misses it reads the table again when
// its stream is back (onCatchUp) or it is opened again.
func (s *Service) tellWatchers(ctx context.Context, c Change) {
	if s.watchers == nil || c.Table == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	data := map[string]any{"table": c.Table}
	if c.Gone && len(c.Rows) == 0 {
		data["gone"] = true
	}
	go func() {
		if err := s.watchers.PublishWatchers(ctx, watchTopic(c.Table), LiveEvent, data); err != nil {
			slog.WarnContext(ctx, "tables: live event not sent", "table", c.Table, "err", err)
		}
	}()
}

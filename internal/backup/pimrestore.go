package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/backup/dbcopy"
	"hearth/internal/db/store"
	"hearth/internal/pim"
)

// Restoring one person's calendars and contacts. They live in the
// database, which a run holds whole (dbcopy), so the run's database part
// is loaded into a throwaway database (only the two tables needed:
// dbcopy.LoadTables), the person's calendars, task lists and address books
// are read from it, and each comes back as a new collection of the person
// it is restored into, named "<name> (backup <date>)" after the run's day, beside what is
// there now and never over it, as restored files go into a new folder.
//
// Everything is written through pim with pim.OriginRestore, so nothing is
// scheduled: no attendee is invited again and no organizer answered.
// Subscriptions are left out (they fill again from their address), and so
// are shares, which name people as they were then.

// pimTables are the tables a restore of calendars and contacts reads.
var pimTables = []string{"pim_collections", "pim_objects"}

// oldCollection is one collection as the backup holds it. The columns are
// read by name with plain SQL: the throwaway database is at the run's own
// schema, which may be older than this binary's queries.
type oldCollection struct {
	id                       int64
	kind, name, color, descr string
	zone                     string
	components               []string
}

func (s *Service) restorePIM(ctx context.Context, req RestoreAsk, rep *PiecesReport) error {
	if s.d.PIM == nil {
		return errors.New("calendars and contacts are off on this server")
	}
	kind, idText, _ := strings.Cut(req.Storage, ":")
	from, err := strconv.ParseInt(idText, 10, 64)
	if kind != "home" || err != nil {
		return errors.New("calendars and contacts are restored from a person")
	}
	u, err := store.New(s.d.Pool).GetUser(ctx, req.Into)
	if err != nil {
		return fmt.Errorf("the person to restore into: %w", err)
	}
	rep.Into = u.Username
	into := pim.User{ID: u.ID, Username: u.Username}
	if u.Email != nil {
		into.Email = *u.Email
	}

	_, data, keys, err := s.repos(ctx)
	if err != nil {
		return err
	}
	defer data.close()
	defer keys.close()
	m, err := findRun(ctx, data.repo, req.Run)
	if err != nil {
		return err
	}
	rep.Run = m.Run
	rec, ok := m.Part(partDatabase)
	if !ok {
		return errors.New("this backup holds no database")
	}
	pool, cleanup, err := s.throwawayDatabase(ctx)
	if err != nil {
		return fmt.Errorf("a throwaway database: %w", err)
	}
	defer cleanup()
	if _, err := s.streamPart(ctx, data.repo, rec, func(r io.Reader) (any, error) {
		return dbcopy.LoadTables(ctx, pool, r, pimTables...)
	}); err != nil {
		return err
	}
	colls, err := oldCollections(ctx, pool, from)
	if err != nil {
		return err
	}
	if len(colls) == 0 {
		return errors.New("this backup holds no calendars or contacts of that person")
	}
	label := m.Started.In(s.d.Zone).Format("2006-01-02")
	for _, c := range colls {
		if err := ctx.Err(); err != nil {
			return err
		}
		made, err := s.d.PIM.CreateCollection(ctx, into, pim.NewCollection{Kind: c.kind, Name: restoredName(c.name, label),
			Description: c.descr, Color: c.color, TimeZone: c.zone, Components: c.components})
		if err != nil {
			rep.Errors = appendErr(rep.Errors, c.name, err)
			continue
		}
		rep.Collections++
		if err := s.restoreItems(ctx, pool, into, c, made, rep); err != nil {
			return err
		}
	}
	return nil
}

// oldCollections lists a person's calendars, task lists and address
// books in the restored database, in their order.
func oldCollections(ctx context.Context, pool *pgxpool.Pool, owner int64) ([]oldCollection, error) {
	rows, err := pool.Query(ctx, `SELECT id, kind, name, color, description, timezone, components FROM pim_collections
		WHERE owner_id = $1 AND kind IN ('calendar', 'addressbook') ORDER BY kind, sort_order, id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []oldCollection
	for rows.Next() {
		var c oldCollection
		if err := rows.Scan(&c.id, &c.kind, &c.name, &c.color, &c.descr, &c.zone, &c.components); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// restoreItems writes one collection's events, tasks or cards into the
// new collection made for it. One that cannot be written is named in the
// report and the rest go on.
func (s *Service) restoreItems(ctx context.Context, pool *pgxpool.Pool, into pim.User, c oldCollection, to pim.Collection, rep *PiecesReport) error {
	rows, err := pool.Query(ctx, `SELECT uri, data FROM pim_objects WHERE collection_id = $1 ORDER BY id`, c.id)
	if err != nil {
		return err
	}
	type item struct{ uri, data string }
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.uri, &it.data); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, it := range items {
		if _, _, err := s.d.PIM.PutObject(ctx, into, to, it.uri, []byte(it.data),
			pim.Put{IfNoneMatch: true, Origin: pim.OriginRestore}); err != nil {
			rep.Errors = appendErr(rep.Errors, c.name+"/"+it.uri, err)
			continue
		}
		rep.Items++
	}
	return nil
}

// restoredName is "<name> (backup <date>)", the name cut so the whole
// stays within pim's 200 characters.
func restoredName(name, date string) string {
	tail := " (backup " + date + ")"
	room := 200 - len(tail)
	for len(name) > room {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name + tail
}

package pim_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/pim"
)

// A new account's first page asks for its calendars, contacts and tasks at
// once: every request making the defaults ends well, and the account has
// one Personal calendar and one address book. Live Postgres logged a
// unique violation for each such race (2026-11-28 to 2026-12-03, one or
// two per new account) before the insert took a taken address quietly.
func TestDefaultsMadeOnceUnderRace(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.p.Collections(e.ctx, a, "")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	rows, err := e.q.OwnCollections(e.ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, r := range rows {
		count[r.Kind+"/"+r.Uri]++
	}
	if count["calendar/"+pim.DefaultCalendar] != 1 || count["addressbook/"+pim.DefaultAddressBook] != 1 {
		t.Fatalf("collections %v", count)
	}
}

// Making a collection at a taken address answers pgx.ErrNoRows and leaves
// a transaction it runs in usable: a unique violation would have aborted
// it (the task Inbox is made inside one).
func TestCreateCollectionTakenKeepsTransaction(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	if _, err := e.p.Collections(e.ctx, a, ""); err != nil { // the defaults
		t.Fatal(err)
	}
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	q := store.New(tx)
	cp := store.CountOwnCollectionsParams{OwnerID: a.ID, Kind: pim.KindCalendar}
	before, err := q.CountOwnCollections(e.ctx, cp)
	if err != nil {
		t.Fatal(err)
	}
	p := store.CreateCollectionParams{OwnerID: a.ID, Kind: pim.KindCalendar, Uri: "work", Name: "Work", Components: []string{pim.CompEvent}}
	if _, err := q.CreateCollection(e.ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateCollection(e.ctx, p); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("taken address: %v", err)
	}
	if n, err := q.CountOwnCollections(e.ctx, cp); err != nil || n != before+1 {
		t.Fatalf("after the taken address: %d %v", n, err)
	}
	// The service still names a taken address it was asked for.
	if _, err := e.p.CreateCollection(e.ctx, a, pim.NewCollection{Kind: pim.KindAddressBook, URI: pim.DefaultAddressBook, Name: "Again"}); !errors.Is(err, pim.ErrExists) {
		t.Fatalf("explicit taken address: %v", err)
	}
	// And numbers one made from a name.
	c, err := e.p.CreateCollection(e.ctx, a, pim.NewCollection{Kind: pim.KindCalendar, Name: "Personal", Components: []string{pim.CompEvent}})
	if err != nil || c.URI != "personal-2" {
		t.Fatalf("from a name: %+v %v", c, err)
	}
}

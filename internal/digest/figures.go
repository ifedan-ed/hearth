package digest

import (
	"context"
	"errors"
	"math"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/stats"
	"hearth/internal/tally"
)

// Figures are the week's plain numbers, by area. A change is nil when
// there is no figure from a week before to compare with (the first week).
type Figures struct {
	People   People
	Files    Files
	Sharing  Sharing
	Calendar Calendar
	Notes    Notes
	Copilot  Copilot
	System   System
}

// People: accounts and signing in.
type People struct {
	// Accounts are the enabled ones, guests included.
	Accounts       int64
	AccountsChange *int64
	Guests         int64
	SignIns        int64
	// PeopleSignedIn: the accounts behind SignIns that still exist;
	// DeletedSignedIn those deleted since (a test's temporary accounts).
	PeopleSignedIn  int64
	DeletedSignedIn int64
	// FailedSignIns: wrong passwords and wrong second-factor codes.
	FailedSignIns int64
	// LockedOut: accounts whose sign-in was held back by a wait
	// (internal/auth/tries); NamesLockedOut the names held back that are
	// no account (guesses, a client's old login).
	LockedOut      int64
	NamesLockedOut int64
	AppPasswords   int64
	Passkeys       int64
	// Devices: phones registered for the app's notifications.
	Devices int64
}

// Files: storage and links.
type Files struct {
	StorageBytes  int64
	StorageChange *int64
	FilesAdded    int64
	LinksCreated  int64
	// LinksExpiring: links that stop working in the coming week.
	LinksExpiring int64
}

// Sharing: shares and Spaces.
type Sharing struct {
	// Internal: with people, groups and teams on this server.
	Internal       int64
	ByMail         int64
	Federated      int64
	SpacesMade     int64
	PagesPublished int64
	PagesEdited    int64
}

// Calendar: events in calendars (not subscriptions).
type Calendar struct {
	Added, Changed int64
}

// Notes: pages.
type Notes struct {
	Created, Edited int64
}

// Copilot: counts only.
type Copilot struct {
	Questions, People, Chats, Actions int64
}

// System: what runs and how fast.
type System struct {
	Instances     []Instance
	DatabaseBytes int64
	// Slowest: the routes with the slowest 95th percentile.
	Slowest []Route
}

// Instance is one running Hearth.
type Instance struct {
	Release string
	Started time.Time
}

// Route is one route's request times over the week.
type Route struct {
	Method, Route string
	N             int64
	MeanMS        float64
	// P95MS is the upper bound of the time bucket the 95th percentile
	// falls in; +Inf past the last bound.
	P95MS float64
}

// Slowest lists at most this many routes, each with at least minRequests
// in the week (a route used twice says nothing about speed).
const (
	slowestShown = 5
	minRequests  = 20
)

// seenWithin is how recently an instance must have flushed to count as
// running (internal/stats flushes every five minutes).
const seenWithin = 3 * stats.FlushEvery

// figures measures the week [since, until).
func (s *Service) figures(ctx context.Context, since, until time.Time) (Figures, error) {
	q := store.New(s.d.Pool)
	var f Figures
	var err error
	w := func(e error) bool {
		if err == nil {
			err = e
		}
		return err == nil
	}
	weekAgo, err0 := s.weekBefore(ctx, until)
	if !w(err0) {
		return f, err
	}

	acc, e := q.DigestAccounts(ctx)
	w(e)
	f.People.Accounts, f.People.Guests = acc.Enabled, acc.Guests
	au, e := q.DigestAudit(ctx, store.DigestAuditParams{Since: since, Until: until})
	w(e)
	f.People.SignIns, f.People.PeopleSignedIn, f.People.DeletedSignedIn = au.Signins, au.PeopleSignedIn, au.DeletedSignedIn
	f.People.FailedSignIns, f.People.LockedOut, f.People.NamesLockedOut = au.Failed, au.LockedOut, au.NamesLockedOut
	f.People.AppPasswords, f.People.Passkeys = au.AppPasswords, au.Passkeys
	f.People.Devices, e = q.DigestDevices(ctx, store.DigestDevicesParams{Since: since, Until: until})
	w(e)

	f.Files.StorageBytes, e = q.DigestStorage(ctx)
	w(e)
	f.Files.FilesAdded, e = q.DigestFilesAdded(ctx, store.DigestFilesAddedParams{Since: since, Until: until})
	w(e)
	sh, e := q.DigestShares(ctx, store.DigestSharesParams{Since: since, Until: until})
	w(e)
	f.Files.LinksCreated = sh.Links
	f.Sharing.Internal, f.Sharing.ByMail, f.Sharing.Federated = sh.Internal, sh.ByMail, sh.Federated
	now, soon := s.d.Now(), s.d.Now().Add(7*24*time.Hour)
	f.Files.LinksExpiring, e = q.DigestLinksExpiring(ctx, store.DigestLinksExpiringParams{Now: &now, Until: &soon})
	w(e)
	if weekAgo != nil {
		a := f.People.Accounts - int64(weekAgo.Accounts)
		b := f.Files.StorageBytes - weekAgo.StorageBytes
		f.People.AccountsChange, f.Files.StorageChange = &a, &b
	}

	si, e := q.DigestSpaces(ctx, store.DigestSpacesParams{Since: since, Until: until})
	w(e)
	f.Sharing.SpacesMade, f.Sharing.PagesPublished, f.Sharing.PagesEdited = si.SpacesMade, si.Published, si.Edited
	ev, e := q.DigestEvents(ctx, store.DigestEventsParams{Since: since, Until: until})
	w(e)
	f.Calendar = Calendar{Added: ev.Added, Changed: ev.Changed}
	no, e := q.DigestNotes(ctx, store.DigestNotesParams{Since: since, Until: until})
	w(e)
	f.Notes = Notes{Created: no.Created, Edited: no.Edited}
	cp, e := q.DigestCopilot(ctx, store.DigestCopilotParams{Since: since, Until: until})
	w(e)
	f.Copilot = Copilot{Questions: cp.Questions, People: cp.People, Chats: cp.Chats, Actions: cp.Actions}

	ins, e := q.StatsInstances(ctx, now.Add(-seenWithin))
	w(e)
	for _, i := range ins {
		f.System.Instances = append(f.System.Instances, Instance{Release: i.Release, Started: i.StartedAt})
	}
	f.System.DatabaseBytes, e = q.DigestDatabaseSize(ctx)
	w(e)
	routes, e := q.StatsRoutes(ctx, store.StatsRoutesParams{Since: stats.Day(since), Until: stats.Day(until)})
	w(e)
	f.System.Slowest = slowest(routes)
	return f, err
}

// weekBefore is the daily figures row of a week before until (the latest
// on or before that day), or nil when none is that old.
func (s *Service) weekBefore(ctx context.Context, until time.Time) (*store.StatsDaily, error) {
	r, err := store.New(s.d.Pool).StatsDayOnOrBefore(ctx, stats.Day(until.Add(-7*24*time.Hour)))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// slowest picks the routes with the slowest 95th percentile, then the
// slowest mean, among those with enough requests.
func slowest(rows []store.StatsRoutesRow) []Route {
	var out []Route
	for _, r := range rows {
		if r.N < minRequests {
			continue
		}
		out = append(out, Route{Method: r.Method, Route: r.Route, N: r.N, MeanMS: r.TotalMs / float64(r.N), P95MS: p95(r.Buckets, r.N)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].P95MS != out[j].P95MS {
			return out[i].P95MS > out[j].P95MS
		}
		if out[i].MeanMS != out[j].MeanMS {
			return out[i].MeanMS > out[j].MeanMS
		}
		return out[i].Route+out[i].Method < out[j].Route+out[j].Method
	})
	if len(out) > slowestShown {
		out = out[:slowestShown]
	}
	return out
}

// p95 is the upper bound of the bucket holding the 95th percentile of n
// requests counted in buckets (tally.Buckets, then one open-ended).
func p95(buckets []int64, n int64) float64 {
	want := int64(math.Ceil(0.95 * float64(n)))
	var seen int64
	for i, c := range buckets {
		seen += c
		if seen >= want {
			if i < len(tally.Buckets) {
				return tally.Buckets[i]
			}
			break
		}
	}
	return math.Inf(1)
}

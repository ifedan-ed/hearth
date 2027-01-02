package orgpolicy

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Sharing is the sharing policy (docs/plans/organisations.md, O5): one
// switch or one number per control, for everyone or a group, the
// strictest wins. internal/shares and internal/publink enforce it, on
// the server: when a share or link is made or changed, and every time a
// link is opened (a link that no longer meets its maker's policy stops
// working, and works again when it does).
type Sharing struct {
	// NoLinks: no public links (file links, links by mail, Tables',
	// Forms' and Spaces' links).
	NoLinks bool `json:"noLinks,omitempty"`
	// NoPublish: no space, wiki or page published to the web (Spaces'
	// public links, internal/spaces publish.go); file links stay as
	// NoLinks says. NoLinks stops these too.
	NoPublish bool `json:"noPublish,omitempty"`
	// LinkPassword: every link has a password.
	LinkPassword bool `json:"linkPassword,omitempty"`
	// LinkDays: every link ends within this many days of being made; 0
	// is no limit.
	LinkDays int `json:"linkDays,omitempty" minimum:"0" maximum:"365"`
	// NoFederation: no sharing with other servers, either way.
	NoFederation bool `json:"noFederation,omitempty"`
	// NoGuests: no sharing with addresses outside (guests).
	NoGuests bool `json:"noGuests,omitempty"`
	// WatermarkLinks: PDFs and pictures opened, previewed or downloaded
	// through the people's public links carry a visible mark (the link
	// and the time; internal/watermark).
	WatermarkLinks bool `json:"watermarkLinks,omitempty"`
	// WatermarkViews: PDFs and pictures the people open without the
	// right to change them (shared with them, a space they only read)
	// carry their own name and address and the time.
	WatermarkViews bool `json:"watermarkViews,omitempty"`
	// WatermarkOffice: Office documents the two above would cover open
	// in Hearth Office's secure view with the same mark (view only, no
	// download or print).
	WatermarkOffice bool `json:"watermarkOffice,omitempty"`
}

// stricter is the stricter of two sharing policies: any switch on wins,
// the shorter limit of days.
func (a Sharing) stricter(b Sharing) Sharing {
	return Sharing{NoLinks: a.NoLinks || b.NoLinks, NoPublish: a.NoPublish || b.NoPublish, LinkPassword: a.LinkPassword || b.LinkPassword,
		LinkDays: shortest(a.LinkDays, b.LinkDays), NoFederation: a.NoFederation || b.NoFederation, NoGuests: a.NoGuests || b.NoGuests,
		WatermarkLinks: a.WatermarkLinks || b.WatermarkLinks, WatermarkViews: a.WatermarkViews || b.WatermarkViews,
		WatermarkOffice: a.WatermarkOffice || b.WatermarkOffice}
}

// OfficeMarked says whether Office documents a mark covers open in
// secure view: the Office switch adds to the links' or the views' one.
func (a Sharing) OfficeMarked() bool {
	return a.WatermarkOffice && (a.WatermarkLinks || a.WatermarkViews)
}

// limitsLinks says whether the policy can stop a link.
func (a Sharing) limitsLinks() bool {
	return a.NoLinks || a.NoPublish || a.LinkPassword || a.LinkDays > 0
}

// Publishes says whether the people may publish spaces to the web.
func (a Sharing) Publishes() bool { return !a.NoLinks && !a.NoPublish }

// Refusals of the sharing policy.
var (
	ErrNoLinks      = fault.New(403, "links_off", "Your organisation does not allow public links")
	ErrNoPublish    = fault.New(403, "publish_off", "Your organisation does not allow publishing to the web")
	ErrLinkPassword = fault.Invalid("link_password_required", "Your organisation requires a password for links")
	ErrLinkEnd      = fault.Invalid("link_end_required", "Your organisation requires links to end sooner")
	ErrNoGuests     = fault.New(403, "guests_off", "Your organisation does not allow sharing with people outside")
	ErrNoFederation = fault.New(403, "federation_off", "Your organisation does not allow sharing with other servers")
)

// NewLink judges a link about to be made or changed: its password and
// its end. A link without an end under a limit of days ends at the
// limit (the policy's own value, said in the answer's expiry); one that
// ends later is refused.
func (a Sharing) NewLink(hasPassword bool, expires *time.Time, now time.Time) (*time.Time, error) {
	switch {
	case a.NoLinks:
		return nil, ErrNoLinks
	case a.LinkPassword && !hasPassword:
		return nil, ErrLinkPassword
	case a.LinkDays == 0:
		return expires, nil
	}
	last := now.Add(time.Duration(a.LinkDays) * 24 * time.Hour)
	if expires == nil {
		return &last, nil
	}
	if expires.After(last) {
		return nil, ErrLinkEnd
	}
	return expires, nil
}

// LinkWorks says whether a link made at created, with or without a
// password and ending at expires, may be opened under the policy now.
func (a Sharing) LinkWorks(hasPassword bool, created time.Time, expires *time.Time) bool {
	switch {
	case a.NoLinks, a.LinkPassword && !hasPassword:
		return false
	case a.LinkDays == 0:
		return true
	}
	// A minute more: the end is reckoned by Hearth's clock (NewLink) and
	// created is the database's, from when its transaction began, so a link
	// to the last day allowed ends a moment after created's.
	return expires != nil && !expires.After(created.Add(time.Duration(a.LinkDays)*24*time.Hour+time.Minute))
}

// Cache is people's policies kept against the policy version (the
// sessions' one, cached for 5 seconds), for checks on paths that run
// often (a public link's every request): one statement per person and
// policy change, per process. Bounded by the people who make links; a
// new version empties it.
type Cache struct {
	pool    *pgxpool.Pool
	version func(ctx context.Context) (int64, error)
	mu      sync.Mutex
	at      int64
	memo    map[int64]Effective
}

// NewCache makes a Cache; version is the policy version (nil: every
// call reads the policy).
func NewCache(pool *pgxpool.Pool, version func(ctx context.Context) (int64, error)) *Cache {
	return &Cache{pool: pool, version: version}
}

// For is the person's policy now.
func (c *Cache) For(ctx context.Context, userID int64) (Effective, error) {
	if c.version == nil {
		return For(ctx, store.New(c.pool), userID)
	}
	v, err := c.version(ctx)
	if err != nil {
		return Effective{}, err
	}
	c.mu.Lock()
	if c.at != v || c.memo == nil {
		c.at, c.memo = v, map[int64]Effective{}
	}
	e, ok := c.memo[userID]
	c.mu.Unlock()
	if ok {
		return e, nil
	}
	if e, err = For(ctx, store.New(c.pool), userID); err != nil {
		return Effective{}, err
	}
	c.mu.Lock()
	if c.at == v {
		c.memo[userID] = e
	}
	c.mu.Unlock()
	return e, nil
}

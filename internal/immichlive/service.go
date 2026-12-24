package immichlive

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/secretbox"
)

// Required are the permissions the pickers need; Sending the one Send to
// Immich needs; Favouring and Trashing Favourite and Delete; Naming the
// people in Photos (what a key may not do is not offered).
var (
	Required  = []string{"user.read", "asset.read", "asset.view", "asset.download", "album.read"}
	Sending   = []string{"asset.upload"}
	Favouring = []string{"asset.update"}
	Trashing  = []string{"asset.delete"}
	Naming    = []string{"person.read"}
)

// Service is the live Immich connections.
type Service struct {
	pool  *pgxpool.Pool
	box   *secretbox.Box
	log   *slog.Logger
	cache *Cache
	// rt replaces every client's transport (tests).
	rt http.RoundTripper

	mu    sync.Mutex
	conns map[int64]*connEntry
	// shown are the ids each connection's answers gave (shown.go).
	shown map[shownKey]*shownIDs
}

// Changing a key removes the entry itself. A read already in flight
// must still own its entry before it can return or cache the old key.
type connEntry struct{ conn *Conn }

// Deps is what the service is built on.
type Deps struct {
	Pool *pgxpool.Pool
	Box  *secretbox.Box
	Log  *slog.Logger
	// Cache keeps thumbnails and previews on disk; nil: none kept.
	Cache *Cache
	// Transport replaces the network in tests.
	Transport http.RoundTripper
}

// New makes the service.
func New(d Deps) *Service {
	return &Service{pool: d.Pool, box: d.Box, log: d.Log, cache: d.Cache, rt: d.Transport, conns: map[int64]*connEntry{},
		shown: map[shownKey]*shownIDs{}}
}

// Conn is one person's connection, as used by a request.
type Conn struct {
	*Client
	User        int64
	URL         string
	Name        string
	ImmichUser  string
	Permissions []string
	at          time.Time
}

// Can says whether the key holds every permission named ("all" holds
// every one).
func (c *Conn) Can(perms ...string) bool {
	if slices.Contains(c.Permissions, "all") {
		return true
	}
	for _, p := range perms {
		if !slices.Contains(c.Permissions, p) {
			return false
		}
	}
	return true
}

// connTTL is how long a connection read from the database is used
// before it is read again: short, so a change made on another instance
// (a key replaced, a disconnect) applies within it.
const connTTL = 30 * time.Second
const maxConnections = 1000

// keyContext binds a sealed key to its owner.
func keyContext(user int64) string { return "immich-key:" + strconv.FormatInt(user, 10) }

// SealedColumns is each person's Immich API key, sealed with the master key
// and bound to their user id (internal/reseal moves it when the master key
// changes, so a new key never leaves connections unreadable).
var SealedColumns = []secretbox.Column{
	{Table: "immich_connections", Column: "key", Fields: []string{"user_id"}, Context: secretbox.ByID(keyContext)},
}

func (s *Service) cached(user int64, reserve bool) (*Conn, *connEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.conns[user]
	if entry != nil && entry.conn != nil {
		if time.Since(entry.conn.at) < connTTL {
			return entry.conn, entry
		}
		delete(s.conns, user)
		entry = nil
	}
	if reserve && entry == nil {
		if len(s.conns) >= maxConnections {
			// Prefer a populated slot. Clearing the whole map would
			// invalidate other users' in-flight reads at capacity.
			var victim int64
			for id, cached := range s.conns {
				victim = id
				if cached.conn != nil {
					break
				}
			}
			delete(s.conns, victim)
		}
		entry = &connEntry{}
		s.conns[user] = entry
	}
	return nil, entry
}

func (s *Service) remember(entry *connEntry, c *Conn) (*Conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conns[c.User] != entry {
		return nil, ErrNotConnected
	}
	if entry.conn == nil {
		entry.conn = c
	}
	return entry.conn, nil
}

// Of is a person's connection, or ErrNotConnected.
func (s *Service) Of(ctx context.Context, user int64) (*Conn, error) {
	c, entry := s.cached(user, true)
	if c != nil {
		return c, nil
	}
	q := store.New(s.pool)
	row, err := q.ImmichConnection(ctx, user)
	if db.NotFound(err) {
		s.mu.Lock()
		if s.conns[user] == entry && entry.conn == nil {
			delete(s.conns, user)
		}
		s.mu.Unlock()
		return nil, ErrNotConnected
	}
	if err != nil {
		return nil, err
	}
	key, err := s.box.Open(row.Key, keyContext(user))
	if err != nil {
		return nil, err
	}
	def, err := q.ImmichDefaultURL(ctx)
	if err != nil {
		return nil, err
	}
	client := NewClient(row.Url, string(key), sameURL(def, row.Url), s.rt)
	client.me = row.ImmichUser
	s.mu.Lock()
	client.shownIDs = s.shownOf(user, row.Url, row.ImmichUser)
	s.mu.Unlock()
	c = &Conn{Client: client, User: user, URL: row.Url, Name: row.Name,
		ImmichUser: row.ImmichUser, Permissions: row.Permissions, at: time.Now()}
	return s.remember(entry, c)
}

func (s *Service) forget(user int64) {
	s.mu.Lock()
	delete(s.conns, user)
	s.mu.Unlock()
}

// Capabilities gives the first screen both flags in one indexed lookup.
// Avoid opening the sealed key or contacting Immich while loading a page.
func (s *Service) Capabilities(ctx context.Context, user int64) (connected, send bool) {
	if c, _ := s.cached(user, false); c != nil {
		return true, c.Can(Sending...)
	}
	permissions, err := store.New(s.pool).ImmichPermissions(ctx, user)
	if db.NotFound(err) {
		return false, false
	}
	if err != nil {
		s.log.WarnContext(ctx, "immich: connection not read", "user", user, "err", err)
		return false, false
	}
	key := Conn{Permissions: permissions}
	return true, key.Can(Sending...)
}

// sameURL says whether a person's address is the admins' default, the
// one address allowed to be private.
func sameURL(def, u string) bool {
	if def == "" {
		return false
	}
	d, err := NormalizeURL(def)
	return err == nil && d == u
}

// ImmichStatus is a person's connection as Settings, Immich shows it.
type ImmichStatus struct {
	Connected  bool   `json:"connected"`
	URL        string `json:"url"`
	Name       string `json:"name,omitempty"`
	DefaultURL string `json:"defaultUrl"`
	// Send: the key may send pictures to Immich.
	Send bool `json:"send"`
	// Favourite: the key may set favourites (asset.update).
	Favourite bool `json:"favourite"`
	// Trash: the key may move pictures to Immich's trash (asset.delete).
	Trash bool `json:"trash"`
	// People: the key may read the people Immich knows (person.read).
	People bool `json:"people"`
}

// StatusOf reads a person's status.
func (s *Service) StatusOf(ctx context.Context, user int64) (ImmichStatus, error) {
	q := store.New(s.pool)
	def, err := q.ImmichDefaultURL(ctx)
	if err != nil {
		return ImmichStatus{}, err
	}
	st := ImmichStatus{DefaultURL: def}
	row, err := q.ImmichConnection(ctx, user)
	if db.NotFound(err) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	c := Conn{Permissions: row.Permissions}
	st.Connected, st.URL, st.Name = true, row.Url, row.Name
	st.Send = c.Can(Sending...)
	st.Favourite = c.Can(Favouring...)
	st.Trash = c.Can(Trashing...)
	st.People = c.Can(Naming...)
	return st, nil
}

// Connect checks an address and key and keeps them: the server must
// answer as Immich 3.x or 4.x, and the key must hold the permissions the
// pickers need.
func (s *Service) Connect(ctx context.Context, user int64, rawURL, key string) (ImmichStatus, error) {
	u, err := NormalizeURL(rawURL)
	if err != nil {
		return ImmichStatus{}, err
	}
	if key == "" || len(key) > 256 {
		return ImmichStatus{}, fault.Invalid("immich_key", "Give your Immich API key")
	}
	def, err := store.New(s.pool).ImmichDefaultURL(ctx)
	if err != nil {
		return ImmichStatus{}, err
	}
	c := NewClient(u, key, sameURL(def, u), s.rt)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := c.Version(ctx); err != nil {
		if _, ok := fault.As(err); ok {
			return ImmichStatus{}, err
		}
		// A third-party server's response can echo private request data.
		s.log.InfoContext(ctx, "immich: address not answering", "user", user)
		return ImmichStatus{}, fault.New(502, "immich_unreachable", "Immich did not answer at that address")
	}
	me, err := c.Me(ctx)
	if err != nil {
		return ImmichStatus{}, Public(err)
	}
	conn := Conn{Permissions: me.Permissions}
	var missing []string
	for _, p := range Required {
		if !conn.Can(p) {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		return ImmichStatus{}, fault.Invalid("immich_permission", "The API key lacks: "+join(missing))
	}
	sealed, err := s.box.Seal([]byte(key), keyContext(user))
	if err != nil {
		return ImmichStatus{}, err
	}
	if err := store.New(s.pool).SaveImmichConnection(ctx, store.SaveImmichConnectionParams{UserID: user, Url: u, Key: sealed,
		ImmichUser: me.ID, Name: trim(me.Name, 200), Permissions: me.Permissions}); err != nil {
		return ImmichStatus{}, err
	}
	s.forget(user)
	return s.StatusOf(ctx, user)
}

// Disconnect forgets a person's connection and key.
func (s *Service) Disconnect(ctx context.Context, user int64) error {
	_, err := store.New(s.pool).DeleteImmichConnection(ctx, user)
	s.forget(user)
	return err
}

// DefaultURL is the admins' default address ("" when none).
func (s *Service) DefaultURL(ctx context.Context) (string, error) {
	return store.New(s.pool).ImmichDefaultURL(ctx)
}

// SetDefaultURL sets it ("" clears it).
func (s *Service) SetDefaultURL(ctx context.Context, raw string) (string, error) {
	u := ""
	if raw != "" {
		var err error
		if u, err = NormalizeURL(raw); err != nil {
			return "", err
		}
	}
	if err := store.New(s.pool).SetImmichDefaultURL(ctx, u); err != nil {
		return "", err
	}
	s.mu.Lock()
	clear(s.conns)
	s.mu.Unlock()
	return u, nil
}

func join(v []string) string {
	out := ""
	for i, s := range v {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

// trim keeps at most n bytes of s, never cutting a character in two.
func trim(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

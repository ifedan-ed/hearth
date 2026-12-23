package savedpages

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/netguard"
	"hearth/internal/secretbox"
)

// keyContext binds a sealed key to its owner.
func keyContext(user int64) string { return "saved-pages-key:" + strconv.FormatInt(user, 10) }

// SealedColumns is each person's archive key, for a change of the master
// key (internal/reseal).
var SealedColumns = []secretbox.Column{{
	Table: "saved_pages_connections", Column: "key", Fields: []string{"user_id"}, Context: secretbox.ByID(keyContext),
}}

// soon is how long before a key's end Settings says so.
const soon = 14 * 24 * time.Hour

// SavedPagesOffer is the archive the administrators offer.
type SavedPagesOffer struct {
	// URL is its address as people open it ("": none offered).
	URL string `json:"url"`
	// ServerURL is where this server reaches it ("": the same address).
	// It, or URL without it, may be on a private network.
	ServerURL string `json:"serverUrl"`
}

// SavedPagesStatus is a person's connection as Settings shows it.
type SavedPagesStatus struct {
	Connected bool   `json:"connected"`
	URL       string `json:"url"`
	// OfferedURL is the administrators' address, filled in for a person
	// who connects.
	OfferedURL string `json:"offeredUrl"`
	// Moved: the offered archive is reached elsewhere now; connect again.
	Moved      bool       `json:"moved,omitempty"`
	KeyExpires *time.Time `json:"keyExpires,omitempty"`
	KeyState   string     `json:"keyState,omitempty" enum:"expired,soon"`
}

func keyState(at *time.Time) string {
	switch {
	case at == nil:
		return ""
	case !at.After(time.Now()):
		return "expired"
	case time.Until(*at) < soon:
		return "soon"
	}
	return ""
}

// Offer is the address offered.
func (s *Service) Offer(ctx context.Context) (SavedPagesOffer, error) {
	row, err := store.New(s.pool).SavedPagesOffer(ctx)
	if db.NotFound(err) {
		return SavedPagesOffer{}, nil
	}
	return SavedPagesOffer{URL: row.Url, ServerURL: row.ServerUrl}, err
}

// SetOffer sets it ("" for none). Connections made to it before are asked
// to connect again when the server address changes (of): nobody's key is
// sent to a place it was not given for.
func (s *Service) SetOffer(ctx context.Context, o SavedPagesOffer) (SavedPagesOffer, error) {
	q := store.New(s.pool)
	if strings.TrimSpace(o.URL) == "" {
		if strings.TrimSpace(o.ServerURL) != "" {
			return SavedPagesOffer{}, fault.Invalid("saved_pages_url", "Give the address people open the archive at")
		}
		return SavedPagesOffer{}, q.DeleteSavedPagesOffer(ctx)
	}
	var err error
	if o.URL, err = address(o.URL); err != nil {
		return SavedPagesOffer{}, err
	}
	if strings.TrimSpace(o.ServerURL) == "" {
		o.ServerURL = ""
	} else if o.ServerURL, err = address(o.ServerURL); err != nil {
		return SavedPagesOffer{}, err
	}
	return o, q.SaveSavedPagesOffer(ctx, store.SaveSavedPagesOfferParams{Url: o.URL, ServerUrl: o.ServerURL})
}

// address checks an archive's address as typed: a site's root.
func address(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		strings.Trim(u.Path, "/") != "" {
		return "", fault.Invalid("saved_pages_url", "Give the archive's address, as https://archive.example.org")
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

// Status is a person's connection.
func (s *Service) Status(ctx context.Context, user int64) (SavedPagesStatus, error) {
	offer, err := s.Offer(ctx)
	if err != nil {
		return SavedPagesStatus{}, err
	}
	st := SavedPagesStatus{OfferedURL: offer.URL}
	row, err := store.New(s.pool).SavedPagesConnection(ctx, user)
	if db.NotFound(err) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	st.Connected, st.URL, st.KeyExpires, st.KeyState = true, row.Url, row.KeyExpires, keyState(row.KeyExpires)
	_, err = s.of(ctx, user)
	if st.Moved = errors.Is(err, ErrMoved); st.Moved {
		err = nil
	}
	return st, err
}

// secure says whether an address keeps what is sent to it from being read
// on the way. A key here is an archive administrator's: it goes over plain
// HTTP only to the place the administrators offer (on their own network,
// usually on the same machine), never to one a person typed.
func secure(address string) bool { return strings.HasPrefix(address, "https://") }

// checkLimit is how long a check may take.
const checkLimit = 20 * time.Second

// Connect checks an address and key and keeps them. The archive must
// answer, take the key and open a page's files.
func (s *Service) Connect(ctx context.Context, user int64, rawURL, key string) (SavedPagesStatus, error) {
	u, err := address(rawURL)
	if err != nil {
		return SavedPagesStatus{}, err
	}
	if key = strings.TrimSpace(key); key == "" || len(key) > 512 || strings.ContainsAny(key, " \r\n\t") {
		return SavedPagesStatus{}, fault.Invalid("saved_pages_key", "Give your key for the archive")
	}
	offer, err := s.Offer(ctx)
	if err != nil {
		return SavedPagesStatus{}, err
	}
	offered, server := offer.URL == u, ""
	if offered {
		server = offer.ServerURL
	} else if !secure(u) {
		return SavedPagesStatus{}, ErrPlain
	}
	src, err := s.open(u, server, key, offered)
	if err != nil {
		return SavedPagesStatus{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, checkLimit)
	defer cancel()
	h, err := src.Check(cctx)
	if p := problem(err); p != "" {
		s.log.InfoContext(ctx, "saved pages: not connected", "user", user, "problem", p)
		return SavedPagesStatus{}, fault.New(502, "saved_pages_"+p, problems[p])
	}
	if !h.Files {
		return SavedPagesStatus{}, fault.New(502, "saved_pages_files", problems["files"])
	}
	sealed, err := s.box.Seal([]byte(key), keyContext(user))
	if err != nil {
		return SavedPagesStatus{}, err
	}
	if err := store.New(s.pool).SaveSavedPagesConnection(ctx, store.SaveSavedPagesConnectionParams{UserID: user, Url: u, ServerUrl: server, Key: sealed, KeyExpires: h.Key.At}); err != nil {
		return SavedPagesStatus{}, err
	}
	s.forget(user)
	return s.Status(ctx, user)
}

// Disconnect forgets a person's connection and key.
func (s *Service) Disconnect(ctx context.Context, user int64) error {
	err := store.New(s.pool).DeleteSavedPagesConnection(ctx, user)
	s.forget(user)
	return err
}

// SavedPagesTest is a connection test's answer.
type SavedPagesTest struct {
	OK      bool   `json:"ok"`
	Millis  int64  `json:"millis"`
	Version string `json:"version,omitempty"`
	Pages   int    `json:"pages"`
	// Problem says what is wrong, in Hearth's words, never the archive's.
	Problem    string     `json:"problem,omitempty"`
	KeyExpires *time.Time `json:"keyExpires,omitempty"`
	KeyState   string     `json:"keyState,omitempty" enum:"expired,soon"`
}

// Test checks a person's connection now, whether or not the archive was
// down a moment ago.
func (s *Service) Test(ctx context.Context, user int64) (SavedPagesTest, error) {
	c, err := s.of(ctx, user)
	if err != nil {
		return SavedPagesTest{}, err
	}
	tctx, cancel := context.WithTimeout(ctx, checkLimit)
	defer cancel()
	start := time.Now()
	h, err := c.Check(tctx)
	out := SavedPagesTest{Version: h.Version, Pages: h.Pages, Millis: time.Since(start).Milliseconds()}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	s.keepEnd(ctx, c)
	c.mu.Lock()
	out.KeyExpires, out.KeyState = c.ends, keyState(c.ends)
	if err == nil {
		c.down = time.Time{}
	}
	c.mu.Unlock()
	p := problem(err)
	switch {
	case p == "key" && out.KeyState == "expired":
		p = "expired"
	case err == nil && !h.Files:
		p = "files"
	}
	out.OK, out.Problem = p == "", problems[p]
	return out, nil
}

// problems are the kinds of failure in words.
var problems = map[string]string{
	"timeout": "The archive did not answer in time", "unreachable": "The archive could not be reached at that address",
	"private": "That address is on a private network", "certificate": "The archive's certificate is not trusted",
	"key": "The key is wrong or has expired", "expired": "The key has expired",
	"owner":  "The key works only when its owner is an ArchiveBox administrator",
	"answer": "That address is not an ArchiveBox Hearth can read", "files": "The pages are listed, but their files do not open",
}

// problem names the kind of a failure.
func problem(err error) string {
	var (
		status    *StatusError
		verify    *tls.CertificateVerificationError
		authority x509.UnknownAuthorityError
		host      x509.HostnameError
		invalid   x509.CertificateInvalidError
		network   net.Error
	)
	switch {
	case err == nil:
		return ""
	case errors.As(err, &status) && status.Code == http.StatusUnauthorized:
		return "key"
	case errors.As(err, &status) && status.Code == http.StatusForbidden:
		return "owner"
	case errors.As(err, &status) && status.Code < 500, errors.Is(err, ErrUnread):
		return "answer"
	case errors.Is(err, netguard.ErrPrivate):
		return "private"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return "timeout"
	case errors.As(err, &verify), errors.As(err, &authority), errors.As(err, &host), errors.As(err, &invalid):
		return "certificate"
	}
	return "unreachable"
}

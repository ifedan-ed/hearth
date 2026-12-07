// Package mailchannel is the internal API Hearth Mail calls
// (docs/mail-integration.md, section 2): /internal/mail/* on a listener
// of its own (INTERNAL_LISTEN), reached only on the private network and
// never through the public address, every request carrying the shared
// key (MAIL_SERVICE_KEY_FILE; Hearth Mail's HEARTH_MAIL_HEARTH_KEY_FILE).
//
// Hearth owns people, contacts and calendars; Hearth Mail owns mail.
// Through this channel the mail server asks what only Hearth knows:
//
//	GET /internal/mail/contacts/known  is this sender someone the
//	                                   recipient knows (the spam filter)
//	GET /internal/mail/people          recipients for phones and Outlook
//	                                   (ActiveSync ResolveRecipients, GAL)
//	POST /internal/mail/auth           is this the mailbox owner's Mail
//	                                   app password (a mail program's
//	                                   sign-in; auth.go)
//
// POST /internal/mail/events (steps 6 and 8 of the plan) joins here when
// it is built; until then it is 404 like any unknown path, never an
// answer that pretends.
//
// The wire shapes are in docs/mail-integration.md, section 2, and both
// repositories are built from them: change a shape there and on both
// sides, never here alone. The rules live in the packages that own the
// data (internal/mailapp: whose mailbox an address is, who a person
// knows, the ranking; internal/pim: busy times); this package is only
// the door: the key, the parameters, the JSON.
//
// A request names the person by their mailbox's address (`account`). An
// address that is nobody's gets the empty answer, never an error: the
// mail server also holds mailboxes Hearth does not know.
package mailchannel

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"hearth/internal/mailapp"
	"hearth/internal/pim"
)

// Prefix is where the channel lives; nothing else is served on its
// listener, and the public listener answers 404 below "/internal/".
const Prefix = "/internal/mail/"

// Limits of one request (the contract's).
const (
	// maxKnown is the most addresses one contacts/known request asks about.
	maxKnown = 50
	// defaultPeople and maxPeople bound a people answer.
	defaultPeople = 20
	maxPeople     = 100
	// maxAvailability is the longest span busy times are given for: what
	// a phone's scheduling screen shows, with room to spare.
	maxAvailability = 62 * 24 * time.Hour
	// maxBusyPeople is how many of the people found get their busy times:
	// each is a read of every calendar of theirs over the span, and a
	// phone's scheduling screen shows a handful. The others come without
	// busy (absent: not known), as a contact does.
	maxBusyPeople = 20
	// peopleDeadline is the most one people answer may take on Hearth's
	// side, busy times included; past it the request ends as a failure
	// rather than hold a connection and a database session.
	peopleDeadline = 2 * time.Second
)

// Mail is what the channel asks of the mail app (internal/mailapp).
type Mail interface {
	MailboxOwner(ctx context.Context, address string) (mailapp.User, string, bool, error)
	// SigninOwner is whose mailbox an address is for a sign-in: the
	// person it is assigned to, else whose native mailbox it is, never an
	// account address (internal/mailapp owner.go says why).
	SigninOwner(ctx context.Context, address string) (mailapp.SigninOwner, error)
	KnownAddresses(ctx context.Context, u mailapp.User, emails []string) ([]string, error)
	SearchPeople(ctx context.Context, u mailapp.User, q string, limit int) ([]mailapp.PersonHit, error)
}

// Calendars is what it asks of calendars (internal/pim): a member's busy
// times, never what the events are.
type Calendars interface {
	UserByID(ctx context.Context, id int64) (pim.User, error)
	FreeBusy(ctx context.Context, owner pim.User, from, to time.Time) ([]pim.Busy, error)
}

// Deps is what the channel is built on.
type Deps struct {
	// Key is the shared key, as read from MAIL_SERVICE_KEY_FILE.
	Key       string
	Mail      Mail
	Calendars Calendars
	Signin    Signin
	Log       *slog.Logger
}

// server holds the channel's handlers.
type server struct {
	// keySum is the key's SHA-256: the comparison below is then over two
	// values of one length, so its time tells nothing of the key's length
	// either.
	keySum [sha256.Size]byte
	d      Deps
	// refusals holds back the log line of a refused request (refused).
	refusals refusals
}

// New is the channel's whole HTTP surface, for its own listener. The
// returned mux writes the matched pattern into the request, so
// observe.HTTP around it logs and counts by route.
//
// An empty key is a programming mistake (the settings refuse a missing
// or short key before anything starts): every caller would then match
// an empty Bearer value, so New stops rather than serve that.
func New(d Deps) *http.ServeMux {
	return newServer(d, time.Now).mux()
}

// newServer is New with its clock, for the tests of the log's pace.
func newServer(d Deps, now func() time.Time) *server {
	if strings.TrimSpace(d.Key) == "" {
		panic("mailchannel: New without a key")
	}
	return &server{keySum: sha256.Sum256([]byte(d.Key)), d: d, refusals: refusals{now: now, seen: map[string]*refusal{}}}
}

// mux is the channel's routes.
func (s *server) mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc(Prefix+"contacts/known", s.guard(http.MethodGet, s.known))
	mux.HandleFunc(Prefix+"people", s.guard(http.MethodGet, s.people))
	mux.HandleFunc(Prefix+"auth", s.guard(http.MethodPost, s.auth))
	// Anything else: 404, but only to a caller with the key (without it
	// the answer is 401 everywhere, so the paths tell a stranger nothing).
	mux.HandleFunc("/", s.guard("", func(w http.ResponseWriter, _ *http.Request) { fail(w, http.StatusNotFound, "not_found") }))
	return mux
}

// guard checks the key, then the method ("" for any), before h runs.
func (s *server) guard(method string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.keyed(r) {
			s.refused(r)
			fail(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if method != "" && r.Method != method {
			w.Header().Set("Allow", method)
			fail(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		h(w, r)
	}
}

// refuseLogEvery is how often one address's refused requests are
// logged: the first at once, then one line a minute at most, saying how
// many were held back. Something knocking all day on the channel then
// writes a line a minute, not one per request, and is still seen.
const refuseLogEvery = time.Minute

// maxRefusers bounds the addresses remembered for that; past it the
// stale ones are forgotten, and if none is, all are (a flood from many
// addresses then logs a few lines more, never grows the memory).
const maxRefusers = 4096

// refusals is the pace of the refused-request log, per remote address.
type refusals struct {
	mu   sync.Mutex
	now  func() time.Time
	seen map[string]*refusal
}

// refusal is one address's last logged refusal and how many came since.
type refusal struct {
	last time.Time
	held int
}

// refused logs a request without the key, at the pace above. No key
// material in the line: only who asked, for what, and how many such
// requests from there were not logged since the last line.
func (s *server) refused(r *http.Request) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	f := &s.refusals
	f.mu.Lock()
	now := f.now()
	e := f.seen[host]
	if e != nil && now.Sub(e.last) < refuseLogEvery {
		e.held++
		f.mu.Unlock()
		return
	}
	held := 0
	if e != nil {
		held = e.held
	} else if len(f.seen) >= maxRefusers {
		for h, old := range f.seen {
			if now.Sub(old.last) >= refuseLogEvery {
				delete(f.seen, h)
			}
		}
		if len(f.seen) >= maxRefusers {
			clear(f.seen)
		}
	}
	f.seen[host] = &refusal{last: now}
	f.mu.Unlock()
	s.d.Log.WarnContext(r.Context(), "mail channel: a request without the key was refused", "remote", r.RemoteAddr, "path", r.URL.Path, "heldBack", held)
}

// keyed reports whether the request carries the key, compared in
// constant time.
func (s *server) keyed(r *http.Request) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	sum := sha256.Sum256([]byte(got))
	return subtle.ConstantTimeCompare(sum[:], s.keySum[:]) == 1
}

// answer writes a JSON body.
func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// fail writes the contract's error body.
func fail(w http.ResponseWriter, status int, code string) {
	answer(w, status, map[string]string{"error": code})
}

// broken answers a failure of Hearth's own (the database away): logged
// here, and to the mail server only "internal", which it treats as no
// answer.
func (s *server) broken(w http.ResponseWriter, r *http.Request, what string, err error) {
	s.d.Log.ErrorContext(r.Context(), "mail channel: "+what+" failed", "err", err)
	fail(w, http.StatusInternalServerError, "internal")
}

// known answers GET /internal/mail/contacts/known?account=&emails=a,b:
// the addresses among emails that the mailbox's owner knows.
func (s *server) known(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	account := q.Get("account")
	var emails []string
	for _, e := range strings.Split(q.Get("emails"), ",") {
		if e = strings.TrimSpace(e); e != "" {
			emails = append(emails, e)
		}
	}
	switch {
	case account == "" || len(emails) == 0:
		fail(w, http.StatusBadRequest, "bad_request")
		return
	case len(emails) > maxKnown:
		fail(w, http.StatusBadRequest, "too_many_addresses")
		return
	}
	out := struct {
		Known []string `json:"known"`
	}{Known: []string{}}
	u, _, ok, err := s.d.Mail.MailboxOwner(r.Context(), account)
	if err != nil {
		s.broken(w, r, "finding the mailbox's owner", err)
		return
	}
	if ok {
		if out.Known, err = s.d.Mail.KnownAddresses(r.Context(), u, emails); err != nil {
			s.broken(w, r, "the contacts lookup", err)
			return
		}
	}
	answer(w, http.StatusOK, out)
}

// span is one busy time, RFC 3339 in UTC.
type span struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// person is one suggested recipient on the wire.
type person struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Kind  string `json:"kind"`
	// Photo is always empty for now (the contract allows it): a picture
	// needs an address the mail server can fetch it from without the
	// person's session, which does not exist yet.
	Photo string `json:"photo"`
	// Busy is there only when availability was asked and the recipient
	// is a member: empty then means free, absent means not known.
	Busy *[]span `json:"busy,omitempty"`
}

// people answers GET /internal/mail/people?account=&q=&limit=
// [&availability=from,to]: recipients for the words typed, as the
// mailbox's owner would be offered them in Hearth's own composer.
func (s *server) people(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), peopleDeadline)
	defer cancel()
	r = r.WithContext(ctx)
	q := r.URL.Query()
	account := q.Get("account")
	if account == "" {
		fail(w, http.StatusBadRequest, "bad_request")
		return
	}
	limit := defaultPeople
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			fail(w, http.StatusBadRequest, "bad_limit")
			return
		}
		limit = min(n, maxPeople)
	}
	var from, to time.Time
	asked := q.Has("availability")
	if asked {
		a, b, _ := strings.Cut(q.Get("availability"), ",")
		var err1, err2 error
		from, err1 = time.Parse(time.RFC3339, a)
		to, err2 = time.Parse(time.RFC3339, b)
		if err1 != nil || err2 != nil || !to.After(from) || to.Sub(from) > maxAvailability {
			fail(w, http.StatusBadRequest, "bad_availability")
			return
		}
	}
	out := struct {
		People []person `json:"people"`
	}{People: []person{}}
	u, _, ok, err := s.d.Mail.MailboxOwner(r.Context(), account)
	if err != nil {
		s.broken(w, r, "finding the mailbox's owner", err)
		return
	}
	if !ok {
		answer(w, http.StatusOK, out)
		return
	}
	hits, err := s.d.Mail.SearchPeople(r.Context(), u, q.Get("q"), limit)
	if err != nil {
		s.broken(w, r, "the people search", err)
		return
	}
	withBusy := 0
	for _, h := range hits {
		p := person{Name: h.Name, Email: pim.FoldAddress(h.Email), Kind: h.Kind}
		if asked && h.Kind == mailapp.KindPerson && withBusy < maxBusyPeople {
			withBusy++
			busy, err := s.busy(r.Context(), h.UserID, from, to)
			if err != nil {
				s.broken(w, r, "reading busy times", err)
				return
			}
			p.Busy = &busy
		}
		out.People = append(out.People, p)
	}
	answer(w, http.StatusOK, out)
}

// busy is a member's busy times in [from, to), as Hearth's own
// scheduling shows them to anyone signed in: when, never what.
func (s *server) busy(ctx context.Context, userID int64, from, to time.Time) ([]span, error) {
	owner, err := s.d.Calendars.UserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	times, err := s.d.Calendars.FreeBusy(ctx, owner, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]span, len(times))
	for i, b := range times {
		out[i] = span{Start: b.Start.UTC().Format(time.RFC3339), End: b.End.UTC().Format(time.RFC3339)}
	}
	return out, nil
}

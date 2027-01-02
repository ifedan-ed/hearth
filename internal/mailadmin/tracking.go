package mailadmin

import (
	"cmp"
	"context"
	"encoding/json"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/mailprov"
)

// What happened to a message (Administration, Mailboxes, Mail flow): the
// mail server keeps a record of every SMTP session that brought mail and
// of every delivery it tried (its x:Trace objects, for two weeks), and this
// turns the ones that name an address into one entry a message: when, from
// whom, to whom, and how it ended for each. The record also holds the
// subject; it is never read out of it here. A look is written to the
// audit log.

// MailTracks are the messages found, newest first. More says that older
// ones of the time asked for are not in the list.
type MailTracks struct {
	Messages []MailTrack `json:"messages"`
	More     bool        `json:"more"`
}

// MailTrack is one message on its way through the server.
type MailTrack struct {
	ID         string           `json:"id"`
	At         time.Time        `json:"at"`
	From       string           `json:"from"`
	Recipients []TrackRecipient `json:"recipients"`
	// Steps is what happened, in order.
	Steps []TrackStep `json:"steps"`
}

// TrackRecipient is how a message ended for one address.
type TrackRecipient struct {
	Address string `json:"address"`
	// Result: delivered, spam (delivered to Junk), waiting (not yet
	// delivered, being tried), refused, or unknown (taken by the server
	// and no result on record, as when it was cancelled).
	Result string `json:"result" enum:"delivered,spam,waiting,refused,unknown"`
	// Server is who answered, Answer what it said.
	Server  string     `json:"server,omitempty"`
	Answer  string     `json:"answer,omitempty"`
	NextTry *time.Time `json:"nextTry,omitempty"`
}

// TrackStep is one thing that happened to a message.
type TrackStep struct {
	At time.Time `json:"at"`
	// What: received (taken by the server), tried (a delivery that did not
	// work out), and the results of TrackRecipient.
	What    string `json:"what" enum:"received,tried,delivered,spam,waiting,refused"`
	Address string `json:"address,omitempty"`
	Server  string `json:"server,omitempty"`
	Answer  string `json:"answer,omitempty"`
}

// tracksRead is how many of the server's records one look reads, the
// newest of the time asked for.
const tracksRead = 300

// traceJSON is x:Trace as read here: its events, in order.
type traceJSON struct {
	ID     string                    `json:"id"`
	Events map[string]traceEventJSON `json:"events"`
}

type traceEventJSON struct {
	Event string                   `json:"event"`
	At    time.Time                `json:"timestamp"`
	Pairs map[string]tracePairJSON `json:"keyValues"`
}

type tracePairJSON struct {
	Key   string         `json:"key"`
	Value traceValueJSON `json:"value"`
}

// traceValueJSON is one value: text, a number, a list or an event within
// the event (an error's cause).
type traceValueJSON struct {
	Type  string          `json:"@type"`
	Value json.RawMessage `json:"value"`
}

// positioned puts a list of the server's (an object keyed by position)
// back in order.
func positioned[T any](list map[string]T) []T {
	at := make([]int, 0, len(list))
	for k := range list {
		if n, err := strconv.Atoi(k); err == nil {
			at = append(at, n)
		}
	}
	slices.Sort(at)
	out := make([]T, 0, len(at))
	for _, n := range at {
		out = append(out, list[strconv.Itoa(n)])
	}
	return out
}

// texts are the plain values in v: itself, or a list's items.
func (v traceValueJSON) texts() []string {
	switch v.Type {
	case "List":
		var list map[string]traceValueJSON
		if json.Unmarshal(v.Value, &list) != nil {
			return nil
		}
		out := []string{}
		for _, item := range positioned(list) {
			out = append(out, item.texts()...)
		}
		return out
	case "Event", "Null":
		return nil
	}
	if s := ""; json.Unmarshal(v.Value, &s) == nil {
		return []string{s}
	}
	if raw := strings.TrimSpace(string(v.Value)); raw != "" && raw != "null" {
		return []string{raw}
	}
	return nil
}

// all are the texts under key in the event, first is the first of them.
func (e traceEventJSON) all(key string) []string {
	out := []string{}
	for _, p := range positioned(e.Pairs) {
		if p.Key == key {
			out = append(out, p.Value.texts()...)
		}
	}
	return out
}

func (e traceEventJSON) first(key string) string {
	if t := e.all(key); len(t) > 0 {
		return t[0]
	}
	return ""
}

// words is what the event says went wrong: the answer's code and text, or
// the words of the error that caused it.
func (e traceEventJSON) words() string {
	said := strings.Join(append(e.all("details"), e.all("reason")...), ": ")
	if said != "" {
		return strings.TrimSpace(e.first("code") + " " + said)
	}
	for _, p := range positioned(e.Pairs) {
		if p.Value.Type != "Event" || (p.Key != "causedBy" && p.Key != "reason") {
			continue
		}
		var cause traceEventJSON
		if json.Unmarshal(p.Value.Value, &cause.Pairs) == nil {
			if w := cause.words(); w != "" {
				return w
			}
		}
	}
	return e.first("code")
}

// refusals are the reasons this server turns an address or a message away
// while another one is handing it over, in plain words. Its own answer is
// not on the record, only which of these it was.
var refusals = map[string]string{
	"smtp.mailbox-does-not-exist":     "No such mailbox",
	"smtp.relay-not-allowed":          "Not an address of this server",
	"smtp.rcpt-to-greylisted":         "Asked to try again in a few minutes",
	"smtp.rcpt-to-rejected":           "Refused",
	"smtp.mail-from-not-allowed":      "This sender is not allowed",
	"smtp.mail-from-unauthorized":     "Not allowed to send as this address",
	"smtp.mail-from-unauthenticated":  "Not signed in",
	"smtp.too-many-recipients":        "Too many recipients",
	"smtp.message-too-large":          "The message is too large",
	"smtp.daily-send-limit":           "Daily sending limit reached",
	"smtp.rate-limit-exceeded":        "Too much mail at once",
	"smtp.concurrency-limit-exceeded": "Too many connections at once",
	"smtp.loop-detected":              "The message was going round in a circle",
	"smtp.message-parse-failed":       "The message could not be read",
	"queue.quota-exceeded":            "The queue is full",
}

// tried are the events of a delivery that did not work out with one of
// the other server's hosts.
var tried = map[string]bool{
	"delivery.mx-lookup-failed": true, "delivery.ip-lookup-failed": true, "delivery.null-mx": true, "delivery.connect-error": true,
	"delivery.greeting-failed": true, "delivery.ehlo-rejected": true, "delivery.auth-failed": true, "delivery.mail-from-rejected": true,
	"delivery.message-rejected": true, "delivery.start-tls-error": true, "delivery.implicit-tls-error": true, "delivery.rate-limit-exceeded": true,
	"delivery.concurrency-limit-exceeded": true, "message-ingest.error": true,
}

// track is a MailTrack being put together from several records.
type track struct {
	MailTrack
	queueID string
}

// recipient is the entry for address, made (result unknown) when the
// message had none.
func (t *track) recipient(address string) *TrackRecipient {
	for i := range t.Recipients {
		if strings.EqualFold(t.Recipients[i].Address, address) {
			return &t.Recipients[i]
		}
	}
	t.Recipients = append(t.Recipients, TrackRecipient{Address: address, Result: "unknown"})
	return &t.Recipients[len(t.Recipients)-1]
}

// end records how the message ended for address.
func (t *track) end(at time.Time, address, result, server, answer string) {
	r := t.recipient(address)
	r.Result, r.Server, r.Answer = result, server, answer
	t.Steps = append(t.Steps, TrackStep{At: at, What: result, Address: address, Server: server, Answer: answer})
}

// tracksOf puts the server's records together, oldest record first, into
// one entry a message.
func tracksOf(records []traceJSON) []*track {
	b := trackBuilder{byQueue: map[string]*track{}}
	for _, r := range records {
		events := positioned(r.Events)
		if len(events) == 0 {
			continue
		}
		if events[0].Event == "delivery.attempt-start" {
			b.delivery(events)
		} else {
			b.session(r.ID, events)
		}
	}
	return b.out
}

type trackBuilder struct {
	out     []*track
	byQueue map[string]*track
}

// queued is the message the server queued under id: its session's record
// and its deliveries' name the same one.
func (b *trackBuilder) queued(id string, at time.Time, from string, to []string) *track {
	t := b.byQueue[id]
	if t == nil {
		t = &track{MailTrack: MailTrack{ID: "q" + id, At: at, From: strings.Trim(from, "<>"), Recipients: []TrackRecipient{}, Steps: []TrackStep{}}, queueID: id}
		b.byQueue[id] = t
		b.out = append(b.out, t)
	}
	for _, a := range to {
		t.recipient(a)
	}
	return t
}

// session reads an SMTP session in which mail was handed to the server:
// each message it took, and each address or message it turned away.
func (b *trackBuilder) session(id string, events []traceEventJSON) {
	// one is the message being handed over: from MAIL FROM until the
	// server takes it, the next one starts, or the session ends.
	type one struct {
		at      time.Time
		from    string
		named   []string // the recipients accepted so far
		refused []TrackRecipient
		verdict string // the spam filter's
		wrong   string // why the whole message was turned away
		wrongAt time.Time
	}
	var cur *one
	n := 0
	finish := func(t *track) {
		if cur == nil {
			return
		}
		if t == nil && (cur.wrong != "" || len(cur.refused)+len(cur.named) > 0) {
			n++
			t = &track{MailTrack: MailTrack{ID: id + "-" + strconv.Itoa(n), At: cur.at, From: cur.from, Recipients: []TrackRecipient{}, Steps: []TrackStep{}}}
			b.out = append(b.out, t)
			if len(cur.refused)+len(cur.named) == 0 {
				// Turned away before it named a recipient.
				t.Steps = append(t.Steps, TrackStep{At: cur.wrongAt, What: "refused", Answer: cur.wrong})
			}
			for _, a := range cur.named {
				if cur.wrong != "" {
					t.end(cur.wrongAt, a, "refused", "", cur.wrong)
				} else {
					t.recipient(a)
				}
			}
		}
		if t != nil {
			for _, r := range cur.refused {
				t.end(cur.at, r.Address, "refused", "", r.Answer)
			}
		}
		cur = nil
	}
	for _, e := range events {
		switch {
		case e.Event == "smtp.mail-from":
			finish(nil)
			cur = &one{at: e.At, from: strings.Trim(e.first("from"), "<>")}
		case strings.HasPrefix(e.Event, "queue.") && strings.HasSuffix(e.Event, "queued"):
			t := b.queued(e.first("queueId"), e.At, e.first("from"), e.all("to"))
			t.Steps = append(t.Steps, TrackStep{At: e.At, What: "received"})
			finish(t)
		case cur == nil:
			// Turned away at MAIL FROM: no recipient was named yet.
			if why := refusals[e.Event]; why != "" && e.first("from") != "" {
				cur = &one{at: e.At, from: strings.Trim(e.first("from"), "<>"), wrong: why, wrongAt: e.At}
			}
		case e.Event == "smtp.rcpt-to":
			cur.named = append(cur.named, e.all("to")...)
		case e.Event == "spam.classify" && (e.first("result") == "reject" || e.first("result") == "discard"):
			cur.wrong, cur.wrongAt = "Refused as spam", e.At
		case refusals[e.Event] != "":
			if to := e.all("to"); len(to) > 0 {
				for _, a := range to {
					cur.refused = append(cur.refused, TrackRecipient{Address: a, Answer: refusals[e.Event]})
				}
			} else {
				cur.wrong, cur.wrongAt = refusals[e.Event], e.At
			}
		}
	}
	finish(nil)
}

// delivery reads one delivery the server tried.
func (b *trackBuilder) delivery(events []traceEventJSON) {
	start := events[0]
	t := b.queued(start.first("queueId"), start.At, start.first("from"), start.all("to"))
	junk, inbox := false, false
	for _, e := range events {
		junk = junk || e.Event == "message-ingest.spam"
		inbox = inbox || e.Event == "message-ingest.ham"
	}
	for _, e := range events {
		switch e.Event {
		case "delivery.dsn-success":
			result, server, answer := "delivered", e.first("hostname"), e.words()
			if server == "localhost" {
				// Filed in a mailbox here. The record names no address with
				// the verdict: with some in Junk and some not, it stays at
				// delivered.
				server, answer = "", ""
				if junk && !inbox {
					result = "spam"
				}
			}
			t.end(e.At, e.first("to"), result, server, answer)
		case "delivery.dsn-perm-fail":
			server := e.first("hostname")
			if server == "localhost" {
				server = ""
			}
			t.end(e.At, e.first("to"), "refused", server, e.words())
		case "delivery.dsn-temp-fail":
			t.end(e.At, e.first("to"), "waiting", e.first("hostname"), e.words())
		case "delivery.rcpt-to-rejected", "delivery.rcpt-to-failed":
			t.Steps = append(t.Steps, TrackStep{At: e.At, What: "tried", Address: e.first("to"), Server: e.first("hostname"), Answer: e.words()})
		default:
			// Without an MX record the domain's own name is tried: what
			// comes of that is the next event.
			if tried[e.Event] && !strings.Contains(e.first("details"), "attempting implicit MX") {
				server := e.first("hostname")
				if server == "" {
					server = e.first("domain")
				}
				t.Steps = append(t.Steps, TrackStep{At: e.At, What: "tried", Server: server, Answer: e.words()})
			}
		}
	}
}

// queueObjectID is a queue id as the management API writes ids (base 32,
// its own alphabet, no leading zeroes).
func queueObjectID(queueID string) string {
	n, err := strconv.ParseUint(queueID, 10, 64)
	if err != nil {
		return ""
	}
	out := []byte{idDigits[n&31]}
	for n >>= 5; n > 0; n >>= 5 {
		out = append(out, idDigits[n&31])
	}
	slices.Reverse(out)
	return string(out)
}

// idDigits are the digits of the management API's ids, 0 to 31.
const idDigits = "abcdefghijklmnopqrstuvwxyz792013"

// idNumber is the number an object id stands for; false for what is none.
func idNumber(objectID string) (uint64, bool) {
	n := uint64(0)
	for _, c := range objectID {
		d := strings.IndexRune(idDigits, c)
		if d < 0 {
			return 0, false
		}
		n = n<<5 | uint64(d)
	}
	return n, objectID != ""
}

// asked reads the address looked for: a whole address, or a domain (all
// its addresses).
func asked(text string) (string, error) {
	text = strings.ToLower(strings.Trim(strings.TrimSpace(text), "<>"))
	domain := strings.TrimPrefix(text, "@")
	if !strings.Contains(domain, "@") && strings.Contains(domain, ".") && !strings.ContainsAny(domain, " ,;") {
		return domain, nil
	}
	if a, err := mail.ParseAddress(text); err == nil {
		return strings.ToLower(a.Address), nil
	}
	return "", fault.Invalid("address", "Enter an address, or a domain")
}

// names says whether address is the one looked for, or on the domain
// looked for.
func names(looked, address string) bool {
	address = strings.ToLower(address)
	return address == looked || (!strings.Contains(looked, "@") && strings.HasSuffix(address, "@"+looked))
}

// maxLook is the longest time one look may cover.
const maxLook = 31 * 24 * time.Hour

// FindMail looks up what happened to the mail from or to an address
// between two times (a day, as the person asking has it), and writes the
// look to the audit log.
func (s *Service) FindMail(ctx context.Context, actor audit.Actor, address string, from, until time.Time) (MailTracks, error) {
	c, err := s.client()
	if err != nil {
		return MailTracks{}, err
	}
	looked, err := asked(address)
	if err != nil {
		return MailTracks{}, err
	}
	if !until.After(from) || until.Sub(from) > maxLook {
		return MailTracks{}, fault.Invalid("day", "Choose a day")
	}
	// A message is often sent on one day and delivered on the next: the
	// deliveries of the day after belong to the answer.
	later := until.Add(24 * time.Hour)
	records, more, err := s.traces(ctx, c, looked, from, later)
	if err != nil {
		return MailTracks{}, s.refusal(ctx, err)
	}
	// The server finds a record by an address only once the message ended
	// for it there: one still on its way is named by the queue.
	queued, err := queueNaming(ctx, c, looked)
	if err != nil {
		return MailTracks{}, s.refusal(ctx, err)
	}
	if records, err = s.others(ctx, c, records, queued, from, later); err != nil {
		return MailTracks{}, s.refusal(ctx, err)
	}
	found, waiting := []*track{}, map[string]*track{}
	for _, t := range tracksOf(records) {
		if t.At.Before(from) || !t.At.Before(until) {
			continue
		}
		if !names(looked, t.From) && !slices.ContainsFunc(t.Recipients, func(r TrackRecipient) bool { return names(looked, r.Address) }) {
			continue
		}
		found = append(found, t)
		if t.queueID != "" && slices.ContainsFunc(t.Recipients, func(r TrackRecipient) bool { return r.Result == "unknown" || r.Result == "waiting" }) {
			waiting[queueObjectID(t.queueID)] = t
		}
	}
	if err := stillWaiting(ctx, c, waiting); err != nil {
		return MailTracks{}, s.refusal(ctx, err)
	}
	out := MailTracks{Messages: []MailTrack{}, More: more}
	for _, t := range found {
		// The one looked for is named first in the list.
		slices.SortStableFunc(t.Recipients, func(a, b TrackRecipient) int {
			return cmp.Compare(b2i(!names(looked, a.Address)), b2i(!names(looked, b.Address)))
		})
		out.Messages = append(out.Messages, t.MailTrack)
	}
	slices.SortStableFunc(out.Messages, func(a, b MailTrack) int { return b.At.Compare(a.At) })
	return out, db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		return audit.Record(ctx, q, actor, audit.MailTracked, audit.Target{Type: "mail", Name: looked},
			map[string]any{"from": from.UTC().Format(time.RFC3339), "until": until.UTC().Format(time.RFC3339), "found": len(out.Messages)})
	})
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// traces reads the server's records that name looked between two times,
// oldest first, and whether it had more than one look reads.
func (s *Service) traces(ctx context.Context, c *mailprov.Client, looked string, from, until time.Time) ([]traceJSON, bool, error) {
	r, err := c.Batch(ctx,
		mailprov.Invocation{Method: "x:Trace/query", ID: "q", Args: map[string]any{"limit": tracksRead, "calculateTotal": true, "filter": map[string]any{
			"text": looked, "kind": "any", "timestampIsGreaterThanOrEqual": from.UTC().Format(time.RFC3339),
			"timestampIsLessThan": until.UTC().Format(time.RFC3339)}, "sort": []map[string]any{{"property": "timestamp", "isAscending": false}}}},
		mailprov.Invocation{Method: "x:Trace/get", ID: "g", Args: map[string]any{
			"#ids": map[string]any{"resultOf": "q", "name": "x:Trace/query", "path": "/ids"}, "properties": []string{"events"}}},
	)
	if err != nil {
		return nil, false, err
	}
	var q struct {
		Total int `json:"total"`
	}
	var g struct{ List []traceJSON }
	if err := json.Unmarshal(r["q"], &q); err != nil {
		return nil, false, err
	}
	if err := json.Unmarshal(r["g"], &g); err != nil {
		return nil, false, err
	}
	inTurn(g.List)
	return g.List, q.Total > len(g.List), nil
}

// inTurn puts records in the order they began: their ids are times, finer
// than the second their events carry.
func inTurn(list []traceJSON) {
	slices.SortStableFunc(list, func(a, b traceJSON) int {
		x, _ := idNumber(a.ID)
		y, _ := idNumber(b.ID)
		return cmp.Compare(x, y)
	})
}

// atOnce is how many messages' records one request asks for: two calls
// each, of the sixteen the server takes.
const atOnce = 8

// queueNaming are the messages in the queue now from or to the address or
// domain looked for, by their queue ids.
func queueNaming(ctx context.Context, c *mailprov.Client, looked string) (ids []string, err error) {
	var r struct{ IDs []string }
	if err := c.Call(ctx, "x:QueuedMessage/query", map[string]any{"filter": map[string]any{"text": looked}, "limit": waitingShown}, &r); err != nil {
		return nil, err
	}
	for _, id := range r.IDs {
		if n, ok := idNumber(id); ok {
			ids = append(ids, strconv.FormatUint(n, 10))
		}
	}
	return ids, nil
}

// others adds the records the search by address did not give: of the
// messages queued now (queue ids), and of the found ones that went to
// several addresses. Such a message is delivered in several turns, each
// on a record of its own, which names its own recipients only.
func (s *Service) others(ctx context.Context, c *mailprov.Client, records []traceJSON, queued []string, from, until time.Time) ([]traceJSON, error) {
	have := map[string]bool{}
	for _, r := range records {
		have[r.ID] = true
	}
	open := slices.Clone(queued)
	for _, t := range tracksOf(records) {
		if t.queueID != "" && slices.ContainsFunc(t.Recipients, func(r TrackRecipient) bool { return r.Result == "unknown" }) {
			open = append(open, t.queueID)
		}
	}
	slices.Sort(open)
	for ids := range slices.Chunk(slices.Compact(open), atOnce) {
		calls := []mailprov.Invocation{}
		for _, id := range ids {
			calls = append(calls,
				mailprov.Invocation{Method: "x:Trace/query", ID: "q" + id, Args: map[string]any{"limit": tracksRead, "filter": map[string]any{
					"queueId": id, "kind": "any", "timestampIsGreaterThanOrEqual": from.UTC().Format(time.RFC3339),
					"timestampIsLessThan": until.UTC().Format(time.RFC3339)}}},
				mailprov.Invocation{Method: "x:Trace/get", ID: "g" + id, Args: map[string]any{
					"#ids": map[string]any{"resultOf": "q" + id, "name": "x:Trace/query", "path": "/ids"}, "properties": []string{"events"}}})
		}
		r, err := c.Batch(ctx, calls...)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			var g struct{ List []traceJSON }
			if err := json.Unmarshal(r["g"+id], &g); err != nil {
				return nil, err
			}
			for _, t := range g.List {
				if !have[t.ID] {
					have[t.ID], records = true, append(records, t)
				}
			}
		}
	}
	inTurn(records)
	return records, nil
}

// stillWaiting fills in, from the queue as it is now, the recipients the
// records have no end for: the ones being tried again are waiting. By the
// message's id in the queue.
func stillWaiting(ctx context.Context, c *mailprov.Client, byID map[string]*track) error {
	if len(byID) == 0 {
		return nil
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	var r struct{ List []queuedJSON }
	if err := c.Call(ctx, "x:QueuedMessage/get", map[string]any{"ids": ids, "properties": queuedProps}, &r); err != nil {
		return err
	}
	for _, q := range r.List {
		for _, w := range waitingOf(q).Recipients {
			if w.State == "waiting" {
				e := byID[q.ID].recipient(w.Address)
				e.Result, e.Server, e.Answer, e.NextTry = "waiting", w.Server, w.Reason, w.NextTry
			}
		}
		delete(byID, q.ID)
	}
	// Out of the queue without an end on record: no longer waiting.
	for _, t := range byID {
		for i := range t.Recipients {
			if t.Recipients[i].Result == "waiting" {
				t.Recipients[i].Result = "unknown"
			}
		}
	}
	return nil
}

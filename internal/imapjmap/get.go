package imapjmap

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"mime/quotedprintable"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	gomessage "github.com/emersion/go-message"
)

var defaultEmailProps = []string{"id", "blobId", "threadId", "mailboxIds", "keywords", "size", "receivedAt", "messageId",
	"inReplyTo", "references", "sender", "from", "to", "cc", "bcc", "replyTo", "subject", "sentAt", "hasAttachment", "preview",
	"bodyValues", "textBody", "htmlBody", "attachments"}

// bodyProps need the whole message, not just the cache.
var bodyProps = map[string]bool{"bodyStructure": true, "textBody": true, "htmlBody": true, "attachments": true, "bodyValues": true, "headers": true}

// cachedHeaders are header properties the cache can answer.
var cachedHeaders = map[string]bool{"header:List-Unsubscribe:asURLs": true, "header:List-Unsubscribe-Post:asText": true}

type emailGetArgs struct {
	IDs                 []string `json:"ids"`
	Properties          []string `json:"properties"`
	BodyProperties      []string `json:"bodyProperties"`
	FetchTextBodyValues bool     `json:"fetchTextBodyValues"`
	FetchHTMLBodyValues bool     `json:"fetchHTMLBodyValues"`
	FetchAllBodyValues  bool     `json:"fetchAllBodyValues"`
	MaxBodyValueBytes   int      `json:"maxBodyValueBytes"`
}

func (c *Conn) emailGet(ctx context.Context, _ *exchange, raw json.RawMessage) (reply, error) {
	var args emailGetArgs
	if err := decode(raw, &args); err != nil {
		return reply{}, err
	}
	if args.IDs == nil {
		return reply{}, methodErr("requestTooLarge", "ids are needed")
	}
	props := args.Properties
	if props == nil {
		props = defaultEmailProps
	}
	needBody, needPreview, needThread := false, false, false
	for _, p := range props {
		switch {
		case bodyProps[p], strings.HasPrefix(p, "header:") && !cachedHeaders[p]:
			needBody = true
		case p == "preview":
			needPreview = true
		case p == "threadId":
			needThread = true
		}
	}
	if err := c.listFolders(ctx, false); err != nil {
		return reply{}, err
	}
	if needThread && len(args.IDs) > 0 {
		if err := c.loadCore(ctx); err != nil {
			return reply{}, err
		}
	}
	// Cache the folders the ids point into, then find the messages.
	type found struct {
		ref emailRef
		f   *folder
		m   *message
	}
	var list []found
	notFound := []string{}
	byFolder := map[*folder][]*message{}
	for _, id := range args.IDs {
		r, ok := parseEmailID(id)
		f := c.acct.folders[r.folder]
		if !ok || f == nil {
			notFound = append(notFound, id)
			continue
		}
		if err := c.ensure(ctx, f); err != nil {
			return reply{}, err
		}
		m := c.lookup(id)
		if m == nil {
			notFound = append(notFound, id)
			continue
		}
		list = append(list, found{r, f, m})
		byFolder[f] = append(byFolder[f], m)
	}
	threads := c.threadsNow()
	whole := map[string]any{} // the answers that needed the message itself
	if needBody {
		for f, msgs := range byFolder {
			for _, batch := range batches(msgs) {
				raws, err := c.fetchRaw(ctx, f, batch)
				if err != nil {
					return reply{}, err
				}
				for _, m := range batch {
					if b := raws[m.uid]; b != nil {
						id := emailRef{f.id, f.uidValidity, m.uid}.id()
						whole[id] = c.emailObject(id, f, m, parseMessage(b), threads, props, args)
					}
				}
			}
		}
	} else if needPreview {
		for f, msgs := range byFolder {
			if err := c.loadPreviews(ctx, f, msgs); err != nil {
				return reply{}, err
			}
		}
	}
	out := []any{}
	for _, it := range list {
		id := it.ref.id()
		if o, ok := whole[id]; ok {
			out = append(out, o)
		} else {
			out = append(out, c.emailObject(id, it.f, it.m, nil, threads, props, args))
		}
	}
	return reply{name: "Email/get", args: map[string]any{"accountId": c.account, "state": stateString(c.tag, c.acct.seq), "list": out, "notFound": notFound}}, nil
}

// batchBytes is about how much mail is read at once: the files of fifty
// messages together could be more than the process has memory for.
const batchBytes = 20 << 20

// batches splits msgs into runs of batchBytes at most, or one message.
func batches(msgs []*message) [][]*message {
	var out [][]*message
	from, size := 0, int64(0)
	for i, m := range msgs {
		if size += m.size; i > from && size > batchBytes {
			out = append(out, msgs[from:i])
			from, size = i, m.size
		}
	}
	return append(out, msgs[from:])
}

// emailObject builds one Email with the asked properties.
func (c *Conn) emailObject(id string, f *folder, m *message, p *parsed, threads *threadIndex, props []string, args emailGetArgs) map[string]any {
	// The id comes back whatever was asked (RFC 8620 5.1).
	o := map[string]any{"id": id}
	var text, htmlParts, atts []*part
	if p != nil {
		text, htmlParts, atts = bodies(p.root)
		if m.preview == nil {
			pv := ""
			if len(text) > 0 {
				s, _ := text[0].text()
				pv = previewOf(s, text[0].typ == "text/html")
			}
			m.preview = &pv
		}
	}
	parts := func(list []*part) []any {
		out := []any{}
		for _, x := range list {
			out = append(out, pickBody(bodyPart(x, id, false), args.BodyProperties))
		}
		return out
	}
	tid := threads.of[id]
	if tid == "" {
		tid = threadFor("", id)
	}
	for _, k := range props {
		switch k {
		case "id":
			o[k] = id
		case "blobId":
			o[k] = blobOf(id, "")
		case "threadId":
			o[k] = tid
		case "mailboxIds":
			o[k] = map[string]bool{f.id: true}
		case "keywords":
			o[k] = m.keywords
		case "size":
			o[k] = m.size
		case "receivedAt":
			o[k] = utc(m.received)
		case "sentAt":
			if m.sentAt.IsZero() {
				o[k] = nil
			} else {
				o[k] = m.sentAt.Format(time.RFC3339)
			}
		case "messageId":
			o[k] = idList(m.messageID)
		case "inReplyTo":
			o[k] = nilList(m.inReplyTo)
		case "references":
			o[k] = nilList(m.references)
		case "sender":
			o[k] = nilAddrs(m.sender)
		case "from":
			o[k] = nilAddrs(m.from)
		case "to":
			o[k] = nilAddrs(m.to)
		case "cc":
			o[k] = nilAddrs(m.cc)
		case "bcc":
			o[k] = nilAddrs(m.bcc)
		case "replyTo":
			o[k] = nilAddrs(m.replyTo)
		case "subject":
			o[k] = m.subject
		case "hasAttachment":
			o[k] = m.hasAttach
		case "preview":
			if m.preview != nil {
				o[k] = *m.preview
			} else {
				o[k] = ""
			}
		case "header:List-Unsubscribe:asURLs":
			o[k] = nilList(m.unsubURLs)
		case "header:List-Unsubscribe-Post:asText":
			o[k] = nilIfEmpty(m.unsubPost)
		case "bodyStructure":
			if p != nil {
				o[k] = pickBody(bodyPart(p.root, id, true), args.BodyProperties)
			}
		case "textBody":
			o[k] = parts(text)
		case "htmlBody":
			o[k] = parts(htmlParts)
		case "attachments":
			o[k] = parts(atts)
		case "bodyValues":
			vals := map[string]any{}
			add := func(list []*part) {
				for _, x := range list {
					if strings.HasPrefix(x.typ, "text/") {
						vals[x.path] = bodyValue(x, args.MaxBodyValueBytes)
					}
				}
			}
			if args.FetchTextBodyValues {
				add(text)
			}
			if args.FetchHTMLBodyValues {
				add(htmlParts)
			}
			if args.FetchAllBodyValues && p != nil {
				add(p.root.leaves())
			}
			o[k] = vals
		case "headers":
			if p != nil {
				hs := []any{}
				fields := p.header.Fields()
				for fields.Next() {
					rawv, _ := fields.Raw()
					name, value, _ := strings.Cut(string(rawv), ":")
					hs = append(hs, map[string]string{"name": name, "value": strings.TrimRight(value, "\r\n")})
				}
				o[k] = hs
			}
		default:
			if strings.HasPrefix(k, "header:") && p != nil {
				o[k] = headerForm(p.header, k)
			}
		}
	}
	return o
}

// headerForm answers header:Name[:form] (RFC 8621 4.1.2) for the forms
// that have a single value.
func headerForm(h gomessage.Header, prop string) any {
	parts := strings.Split(prop, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return nil
	}
	name, form := parts[1], "asRaw"
	if len(parts) == 3 {
		form = parts[2]
	}
	v := h.Get(name)
	if v == "" {
		return nil
	}
	switch form {
	case "asRaw":
		return " " + v
	case "asText":
		d, err := new(mime.WordDecoder).DecodeHeader(v)
		if err != nil {
			return v
		}
		return strings.TrimSpace(d)
	case "asURLs":
		return urlList(v)
	case "asMessageIds":
		return msgIDList(v)
	case "asDate":
		if t, err := mailDate(v); err == nil {
			return t.Format(time.RFC3339)
		}
		return nil
	case "asAddresses":
		list, err := parseAddressList(v)
		if err != nil {
			return nil
		}
		return list
	}
	return nil
}

func pickBody(m map[string]any, props []string) map[string]any {
	if props == nil {
		return m
	}
	out := map[string]any{}
	for _, p := range append(props, "subParts") {
		if v, ok := m[p]; ok {
			out[p] = v
		}
	}
	return out
}

func utc(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

func idList(id string) any {
	if id == "" {
		return nil
	}
	return []string{id}
}

func nilList(s []string) any {
	if len(s) == 0 {
		return nil
	}
	return s
}

func nilAddrs[T any](s []T) any {
	if len(s) == 0 {
		return nil
	}
	return s
}

// loadPreviews reads the start of each message's text part, one FETCH per
// distinct part path, and keeps the preview in the cache.
func (c *Conn) loadPreviews(ctx context.Context, f *folder, msgs []*message) error {
	groups := map[string][]*message{}
	for _, m := range msgs {
		if m.preview != nil {
			continue
		}
		if m.previewPart == "" {
			empty := ""
			m.preview = &empty
			continue
		}
		groups[m.previewPart] = append(groups[m.previewPart], m)
	}
	if len(groups) == 0 {
		return nil
	}
	err := c.previewFetch(ctx, f, groups)
	if err != nil && !c.noPartial && isWireError(err) {
		// Some servers (GreenMail) answer a partial FETCH in a form the
		// parser cannot read; the connection is out of step after that.
		// Whole parts from now on: slower, but correct.
		c.noPartial = true
		c.dropCmd()
		return c.previewFetch(ctx, f, groups)
	}
	return err
}

// previewFetch fetches the start (or, without partial FETCH, the whole)
// of each group's text part.
func (c *Conn) previewFetch(ctx context.Context, f *folder, groups map[string][]*message) error {
	return c.withIMAP(ctx, func(l *link) error {
		if l.selected != f.name {
			if _, err := l.selectFolder(f.name); err != nil {
				return err
			}
		}
		for path, group := range groups {
			var set imap.UIDSet
			byUID := map[uint32]*message{}
			for _, m := range group {
				set.AddNum(imap.UID(m.uid))
				byUID[m.uid] = m
			}
			sec := &imap.FetchItemBodySection{Part: pathInts(path), Peek: true}
			if !c.noPartial {
				sec.Partial = &imap.SectionPartial{Offset: 0, Size: 3000}
			}
			res, err := l.c.Fetch(set, &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{sec}}).Collect()
			if err != nil {
				return err
			}
			for _, r := range res {
				m := byUID[uint32(r.UID)]
				if m == nil {
					continue
				}
				var data []byte
				for _, b := range r.BodySection {
					data = b.Bytes
				}
				if len(data) > 3000 {
					data = data[:3000]
				}
				pv := previewOf(decodePartial(data, m.previewEnc, m.previewCharset), m.previewHTML)
				m.preview = &pv
			}
			for _, m := range group {
				if m.preview == nil {
					empty := ""
					m.preview = &empty
				}
			}
		}
		return nil
	})
}

func pathInts(path string) []int {
	var out []int
	for _, s := range strings.Split(path, ".") {
		n := 0
		for _, r := range s {
			n = n*10 + int(r-'0')
		}
		out = append(out, n)
	}
	return out
}

// decodePartial decodes the start of a part: its transfer encoding (a
// cut-off base64 tail is dropped) and its charset.
func decodePartial(data []byte, enc, cs string) string {
	var r io.Reader = bytes.NewReader(data)
	switch enc {
	case "base64":
		clean := bytes.Map(func(r rune) rune {
			if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
				return -1
			}
			return r
		}, data)
		clean = clean[:len(clean)/4*4]
		dec, _ := base64.StdEncoding.DecodeString(string(clean))
		r = bytes.NewReader(dec)
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	}
	b, _ := io.ReadAll(r)
	s, _ := toUTF8(b, cs)
	return s
}

// rawCache keeps the last whole messages read, so opening a message after
// its body was prefetched, or downloading its attachments, costs no FETCH.
type rawCache struct {
	order []string
	data  map[string][]byte
	bytes int
}

const rawCacheBytes = 64 << 20

func (r *rawCache) get(id string) []byte { return r.data[id] }

func (r *rawCache) put(id string, b []byte) {
	if r.data == nil {
		r.data = map[string][]byte{}
	}
	if _, ok := r.data[id]; ok {
		return
	}
	r.data[id] = b
	r.order = append(r.order, id)
	r.bytes += len(b)
	for r.bytes > rawCacheBytes && len(r.order) > 1 {
		old := r.order[0]
		r.order = r.order[1:]
		r.bytes -= len(r.data[old])
		delete(r.data, old)
	}
}

// fetchRaw returns the whole messages, by UID, from the cache or in one
// FETCH for the rest.
func (c *Conn) fetchRaw(ctx context.Context, f *folder, msgs []*message) (map[uint32][]byte, error) {
	out := map[uint32][]byte{}
	var set imap.UIDSet
	missing := false
	for _, m := range msgs {
		id := emailRef{f.id, f.uidValidity, m.uid}.id()
		if b := c.acct.raw.get(id); b != nil {
			out[m.uid] = b
			continue
		}
		set.AddNum(imap.UID(m.uid))
		missing = true
	}
	if !missing {
		return out, nil
	}
	err := c.withIMAP(ctx, func(l *link) error {
		if l.selected != f.name {
			if _, err := l.selectFolder(f.name); err != nil {
				return err
			}
		}
		res, err := l.c.Fetch(set, &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{{Peek: true}}}).Collect()
		if err != nil {
			return err
		}
		for _, r := range res {
			for _, b := range r.BodySection {
				out[uint32(r.UID)] = b.Bytes
				c.acct.raw.put(emailRef{f.id, f.uidValidity, uint32(r.UID)}.id(), b.Bytes)
			}
		}
		return nil
	})
	return out, err
}

func (c *Conn) threadGet(ctx context.Context, _ *exchange, raw json.RawMessage) (reply, error) {
	var args struct {
		IDs []string `json:"ids"`
	}
	if err := decode(raw, &args); err != nil {
		return reply{}, err
	}
	if err := c.loadCore(ctx); err != nil {
		return reply{}, err
	}
	idx := c.threadsNow()
	list := []any{}
	notFound := []string{}
	for _, id := range args.IDs {
		if strings.HasPrefix(id, "t.") {
			// A message on its own: its conversation is itself, if it exists.
			if c.lookup(id[2:]) != nil {
				list = append(list, map[string]any{"id": id, "emailIds": []string{id[2:]}})
				continue
			}
		}
		if m, ok := idx.members[id]; ok {
			list = append(list, map[string]any{"id": id, "emailIds": m})
		} else {
			notFound = append(notFound, id)
		}
	}
	return reply{name: "Thread/get", args: map[string]any{"accountId": c.account, "state": stateString(c.tag, c.acct.seq), "list": list, "notFound": notFound}}, nil
}

func (c *Conn) identityGet(_ context.Context, _ *exchange, raw json.RawMessage) (reply, error) {
	var args struct {
		IDs []string `json:"ids"`
	}
	if err := decode(raw, &args); err != nil {
		return reply{}, err
	}
	list := []any{}
	for i, id := range c.cfg.Identities {
		key := "i" + strconv.Itoa(i)
		if args.IDs != nil && !contains(args.IDs, key) {
			continue
		}
		list = append(list, map[string]any{"id": key, "name": id.Name, "email": id.Email, "replyTo": nil, "bcc": nil,
			"textSignature": id.TextSignature, "htmlSignature": id.HTMLSignature, "mayDelete": false})
	}
	return reply{name: "Identity/get", args: map[string]any{"accountId": c.account, "state": "1", "list": list, "notFound": []string{}}}, nil
}

// identity finds an identity by its Identity/get id.
func (c *Conn) identity(id string) (Identity, bool) {
	for i, idn := range c.cfg.Identities {
		if "i"+strconv.Itoa(i) == id {
			return idn, true
		}
	}
	return Identity{}, false
}

// emailChanges answers from the change log, after checking every cached
// folder with the server.
func (c *Conn) emailChanges(ctx context.Context, _ *exchange, raw json.RawMessage) (reply, error) {
	var args struct {
		SinceState string `json:"sinceState"`
		MaxChanges int    `json:"maxChanges"`
	}
	if err := decode(raw, &args); err != nil {
		return reply{}, err
	}
	since, ok := parseState(c.tag, args.SinceState)
	a := c.acct
	if !ok || since < a.logStart || since > a.seq {
		return reply{}, methodErr("cannotCalculateChanges", "")
	}
	if err := c.listFolders(ctx, false); err != nil {
		return reply{}, err
	}
	if err := c.refreshLoaded(ctx); err != nil {
		return reply{}, err
	}
	// The last change per id since the state; created then destroyed is nothing.
	first := map[string]byte{}
	last := map[string]byte{}
	var order []string
	for _, e := range a.log {
		if e.seq <= since {
			continue
		}
		if _, ok := first[e.id]; !ok {
			first[e.id] = e.kind
			order = append(order, e.id)
		}
		last[e.id] = e.kind
	}
	created, updated, destroyed := []string{}, []string{}, []string{}
	for _, id := range order {
		switch {
		case first[id] == 'c' && last[id] == 'd':
		case first[id] == 'c':
			created = append(created, id)
		case last[id] == 'd':
			destroyed = append(destroyed, id)
		default:
			updated = append(updated, id)
		}
	}
	return reply{name: "Email/changes", args: map[string]any{"accountId": c.account, "oldState": args.SinceState, "newState": stateString(c.tag, a.seq),
		"hasMoreChanges": false, "created": created, "updated": updated, "destroyed": destroyed}}, nil
}

// isWireError says whether err is go-imap failing to parse an answer
// ("imapwire: ..."); the library does not export a type for it.
func isWireError(err error) bool { return strings.Contains(err.Error(), "imapwire:") }

package imapjmap

import (
	"bufio"
	"bytes"
	"context"
	"mime"
	"net/textproto"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"hearth/internal/jmap"
)

// The cache: per folder, every message's headers, flags and structure
// summary, so lists, threads and searches over headers need no FETCH. It
// is filled on first use of a folder (one FETCH of headers only, never
// bodies) and kept current by comparing STATUS: new UIDs are fetched,
// flags are re-read (CHANGEDSINCE when the server has CONDSTORE), and
// UIDs that went are dropped. What changed is written to the change log,
// which Email/changes answers from.

// recheckAfter: a folder checked this recently is trusted without a
// STATUS round trip. Watch marks folders dirty the moment the server
// says something changed, so this only bounds staleness without Watch.
const recheckAfter = 3 * time.Second

// message is one cached message.
type message struct {
	uid        uint32
	keywords   map[string]bool
	deleted    bool // \Deleted: hidden, as other clients hide it
	received   time.Time
	size       int64
	modseq     uint64
	subject    string
	from       []jmap.Address
	sender     []jmap.Address
	to, cc     []jmap.Address
	bcc        []jmap.Address
	replyTo    []jmap.Address
	sentAt     time.Time
	messageID  string
	inReplyTo  []string
	references []string
	unsubURLs  []string
	unsubPost  string
	hasAttach  bool
	// previewPart is the body part the preview is read from, with its
	// encoding; preview is filled on first Email/get that asks for it.
	previewPart, previewEnc, previewCharset string
	previewHTML                             bool
	preview                                 *string
}

// folder is one IMAP mailbox and its cached messages.
type folder struct {
	id, name     string
	parent       string // parent folder id
	role         string
	selectable   bool
	uidValidity  uint32
	uidNext      uint32
	modseq       uint64
	total        uint32
	unseen       uint32
	rawUnseen    uint32 // unseen counting \Deleted ones, as STATUS does
	statusAt     time.Time
	msgs         map[uint32]*message // nil until loaded
	checkedAt    time.Time
	dirty        bool
	fresh        bool // appeared after the first list, and not read yet: its mail is new to the log
	sortOrder    int
	countsLogged [2]uint32 // total and unseen when the log last saw them
}

// logEntry is one change: an email created, updated or destroyed.
type logEntry struct {
	seq  uint64
	id   string
	kind byte // 'c', 'u', 'd'
}

// account is everything the cache knows.
type account struct {
	folders   map[string]*folder // by folder id
	listedAt  time.Time
	seq       uint64 // the change counter; states are made from it
	log       []logEntry
	logStart  uint64 // the oldest seq the log can answer from
	mboxSeq   uint64 // last seq at which a folder's counts or the list changed
	gen       uint64 // bumped on every change to the cache, loads included
	threadGen uint64 // gen the thread index was built at
	threads   *threadIndex
	raw       rawCache
}

func newAccount() *account {
	return &account{folders: map[string]*folder{}, threadGen: ^uint64(0)}
}

const maxLog = 20000

func (a *account) note(kind byte, id string) {
	a.seq++
	a.log = append(a.log, logEntry{a.seq, id, kind})
	if len(a.log) > maxLog {
		drop := len(a.log) - maxLog
		a.logStart = a.log[drop-1].seq
		a.log = append([]logEntry(nil), a.log[drop:]...)
	}
	a.gen++
}

// fetchItems is what the cache keeps of a message: never the body. The
// few headers ENVELOPE lacks come from HEADER.FIELDS, or from the whole
// header on servers that answer HEADER.FIELDS with nothing (GreenMail).
func fetchItems(caps imap.CapSet, wholeHeader bool) *imap.FetchOptions {
	sec := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, Peek: true}
	if !wholeHeader {
		sec.HeaderFields = []string{"References", "In-Reply-To", "List-Unsubscribe", "List-Unsubscribe-Post"}
	}
	return &imap.FetchOptions{
		UID: true, Flags: true, InternalDate: true, RFC822Size: true, Envelope: true,
		BodyStructure: &imap.FetchItemBodyStructure{Extended: true},
		ModSeq:        caps.Has(imap.CapCondStore),
		BodySection:   []*imap.FetchItemBodySection{sec},
	}
}

// fetchNew fetches the cache's items for UIDs above top.
func (c *Conn) fetchNew(l *link, top uint32) ([]*imapclient.FetchMessageBuffer, error) {
	var set imap.UIDSet
	set.AddRange(imap.UID(top+1), 0) // top+1:*
	msgs, err := l.c.Fetch(set, fetchItems(l.caps, c.wholeHeader)).Collect()
	if err != nil || c.wholeHeader || len(msgs) == 0 {
		return msgs, err
	}
	// A server that understood HEADER.FIELDS answers at least the empty
	// line that ends a header; nothing at all means it did not.
	for _, m := range msgs {
		for _, b := range m.BodySection {
			if len(b.Bytes) > 0 {
				return msgs, nil
			}
		}
	}
	c.wholeHeader = true
	return l.c.Fetch(set, fetchItems(l.caps, true)).Collect()
}

// ensure makes f's cache current. A cached folder is first checked with
// STATUS, which costs one round trip and settles the common case
// (nothing changed) without selecting it. Without CONDSTORE a flag
// changed by another client shows only through the unread count or
// IDLE; that is the price of servers without it. Callers hold c.mu.
func (c *Conn) ensure(ctx context.Context, f *folder) error {
	return c.ensureWithin(ctx, f, recheckAfter)
}

// ensureWithin is ensure with its own trust interval; 0 always asks the
// server (a folder the person just opened).
func (c *Conn) ensureWithin(ctx context.Context, f *folder, trust time.Duration) error {
	if !f.selectable {
		return nil
	}
	if f.msgs != nil && !f.dirty && time.Since(f.checkedAt) < trust {
		return nil
	}
	return c.withIMAP(ctx, func(l *link) error {
		if f.msgs != nil && !f.dirty && l.selected != f.name {
			cs := l.caps.Has(imap.CapCondStore)
			st, err := l.c.Status(f.name, &imap.StatusOptions{NumMessages: true, UIDNext: true, UIDValidity: true, NumUnseen: true, HighestModSeq: cs}).Wait()
			if err != nil {
				return err
			}
			if st.UIDValidity == f.uidValidity && uint32(st.UIDNext) == f.uidNext && st.NumMessages != nil && int(*st.NumMessages) == len(f.msgs) &&
				st.NumUnseen != nil && *st.NumUnseen == f.rawUnseen && (!cs || st.HighestModSeq == f.modseq) {
				f.checkedAt = time.Now()
				return nil
			}
		}
		return c.sync(l, f)
	})
}

// refreshLoaded checks every cached folder, and reads a fresh one, so the change log is current
// (Email/changes, Mailbox/changes, Watch).
func (c *Conn) refreshLoaded(ctx context.Context) error {
	for _, f := range c.acct.folders {
		if f.msgs != nil || f.fresh {
			if err := c.ensure(ctx, f); err != nil {
				return err
			}
		}
	}
	return nil
}

// sync brings one folder's cache up to date on l.
func (c *Conn) sync(l *link, f *folder) error {
	sel, err := l.selectFolder(f.name)
	if err != nil {
		return err
	}
	a := c.acct
	full := f.msgs == nil || sel.UIDValidity != f.uidValidity
	if f.msgs != nil && sel.UIDValidity != f.uidValidity {
		// Every old id of this folder is gone.
		for uid := range f.msgs {
			a.note('d', emailRef{f.id, f.uidValidity, uid}.id())
		}
	}
	condstore := l.caps.Has(imap.CapCondStore) && sel.HighestModSeq > 0
	logNew := f.msgs != nil || f.fresh
	if full {
		f.msgs = map[uint32]*message{}
	}
	f.uidValidity = sel.UIDValidity
	// New messages: everything above the highest UID known.
	var top uint32
	for uid := range f.msgs {
		if uid > top {
			top = uid
		}
	}
	if sel.NumMessages > 0 && (full || uint32(sel.UIDNext) == 0 || uint32(sel.UIDNext) > top+1) {
		msgs, err := c.fetchNew(l, top)
		if err != nil {
			return err
		}
		for _, m := range msgs {
			if uint32(m.UID) <= top {
				continue // "n:*" always includes the highest message
			}
			cm := toMessage(m)
			f.msgs[cm.uid] = cm
			if logNew {
				a.note('c', emailRef{f.id, f.uidValidity, cm.uid}.id())
			}
		}
	}
	if !full {
		if err := c.syncFlags(l, f, sel, condstore, top); err != nil {
			return err
		}
	}
	f.uidNext = uint32(sel.UIDNext)
	f.modseq = sel.HighestModSeq
	f.total = uint32(0)
	f.unseen, f.rawUnseen = 0, 0
	for _, m := range f.msgs {
		if !m.keywords["$seen"] {
			f.rawUnseen++
		}
		if m.deleted {
			continue
		}
		f.total++
		if !m.keywords["$seen"] {
			f.unseen++
		}
	}
	f.statusAt = time.Now()
	if f.countsLogged != [2]uint32{f.total, f.unseen} {
		f.countsLogged = [2]uint32{f.total, f.unseen}
		a.seq++
		a.mboxSeq = a.seq
	}
	if full {
		a.gen++
	}
	f.checkedAt = time.Now()
	f.dirty, f.fresh = false, false
	return nil
}

// syncFlags re-reads flags of the messages known before this sync (UIDs
// up to top) and drops the ones that went. With CONDSTORE only changed
// flags are fetched (none at all when HIGHESTMODSEQ stayed); without it
// every flag is read, which on a few thousand messages is one quick
// FETCH and also tells which UIDs still exist.
func (c *Conn) syncFlags(l *link, f *folder, sel *imap.SelectData, condstore bool, top uint32) error {
	a := c.acct
	if top == 0 {
		return nil
	}
	var known imap.UIDSet
	known.AddRange(1, imap.UID(top))
	incremental := condstore && f.modseq > 0
	listed := map[uint32]bool{}
	if !incremental || sel.HighestModSeq != f.modseq {
		opts := &imap.FetchOptions{UID: true, Flags: true, ModSeq: condstore}
		if incremental {
			opts.ChangedSince = f.modseq
		}
		msgs, err := l.c.Fetch(known, opts).Collect()
		if err != nil {
			return err
		}
		for _, m := range msgs {
			uid := uint32(m.UID)
			listed[uid] = true
			cm, ok := f.msgs[uid]
			if !ok {
				continue
			}
			kw, del := keywordsOf(m.Flags)
			if !sameKeywords(kw, cm.keywords) || del != cm.deleted {
				cm.keywords, cm.deleted = kw, del
				cm.modseq = m.ModSeq
				a.note('u', emailRef{f.id, f.uidValidity, uid}.id())
			}
		}
	}
	exists := func(uid uint32) bool { return listed[uid] }
	if incremental {
		// Only changed messages were listed; the count tells whether any
		// went, and then the UIDs that exist are asked for.
		if uint32(len(f.msgs)) == sel.NumMessages {
			return nil
		}
		d, err := l.c.UIDSearch(&imap.SearchCriteria{}, nil).Wait()
		if err != nil {
			return err
		}
		found := uidsIn(d)
		exists = func(uid uint32) bool { return found.Contains(imap.UID(uid)) }
	}
	for uid := range f.msgs {
		if uid <= top && !exists(uid) {
			delete(f.msgs, uid)
			a.note('d', emailRef{f.id, f.uidValidity, uid}.id())
		}
	}
	return nil
}

// toMessage keeps what the cache needs of a FETCH answer.
func toMessage(m *imapclient.FetchMessageBuffer) *message {
	kw, del := keywordsOf(m.Flags)
	cm := &message{uid: uint32(m.UID), keywords: kw, deleted: del, received: m.InternalDate, size: m.RFC822Size, modseq: m.ModSeq}
	if e := m.Envelope; e != nil {
		cm.subject = e.Subject
		cm.from, cm.sender, cm.to, cm.cc = addrs(e.From), addrs(e.Sender), addrs(e.To), addrs(e.Cc)
		cm.bcc, cm.replyTo = addrs(e.Bcc), addrs(e.ReplyTo)
		cm.sentAt = e.Date
		cm.messageID = strings.Trim(e.MessageID, "<> ")
		for _, r := range e.InReplyTo {
			cm.inReplyTo = append(cm.inReplyTo, strings.Trim(r, "<> "))
		}
	}
	for _, s := range m.BodySection {
		hdr := parseHeaderBlock(s.Bytes)
		cm.references = msgIDList(hdr.Get("References"))
		// ENVELOPE's in-reply-to is empty on some servers; the header is not.
		if irt := msgIDList(hdr.Get("In-Reply-To")); len(irt) > 0 {
			cm.inReplyTo = irt
		}
		if u := hdr.Get("List-Unsubscribe"); u != "" {
			cm.unsubURLs = urlList(u)
		}
		cm.unsubPost = strings.TrimSpace(hdr.Get("List-Unsubscribe-Post"))
	}
	if m.BodyStructure != nil {
		summarise(cm, m.BodyStructure)
	}
	return cm
}

// The sender may be the same as From; JMAP's sender is for when it is not.
func addrs(list []imap.Address) []jmap.Address {
	if len(list) == 0 {
		return nil
	}
	out := make([]jmap.Address, 0, len(list))
	dec := new(mime.WordDecoder)
	for _, a := range list {
		if a.Mailbox == "" {
			continue // group syntax markers
		}
		name := a.Name
		if d, err := dec.DecodeHeader(name); err == nil {
			name = d
		}
		email := a.Mailbox
		if a.Host != "" {
			email += "@" + a.Host
		}
		out = append(out, jmap.Address{Name: name, Email: email})
	}
	return out
}

// parseHeaderBlock reads a header block (HEADER.FIELDS answers).
func parseHeaderBlock(b []byte) textproto.MIMEHeader {
	r := textproto.NewReader(bufio.NewReader(bytes.NewReader(append(b, '\r', '\n'))))
	h, _ := r.ReadMIMEHeader()
	return h
}

// msgIDList reads "<a@x> <b@y>" into ["a@x", "b@y"].
func msgIDList(v string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == '\t' || r == ',' || r == '\r' || r == '\n' }) {
		if id := strings.Trim(f, "<>"); id != "" {
			out = append(out, id)
		}
	}
	return out
}

// urlList reads List-Unsubscribe's "<https://...>, <mailto:...>".
func urlList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		p = strings.TrimSpace(p)
		if strings.HasPrefix(p, "<") && strings.HasSuffix(p, ">") {
			out = append(out, p[1:len(p)-1])
		}
	}
	return out
}

// sameKeywords compares two keyword sets.
func sameKeywords(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

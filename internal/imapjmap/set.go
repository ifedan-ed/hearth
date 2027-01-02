package imapjmap

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
)

// Email/set and Email/import. Every change names messages by exact UID;
// nothing is ever selected by a search or a pattern, and expunging is
// UID EXPUNGE of exactly the UIDs being removed (RFC 4315), never a plain
// EXPUNGE, which would also remove whatever else another client had
// flagged \Deleted. A server with neither MOVE nor UIDPLUS cannot move or
// delete safely, so it is refused rather than risked.

type setArgs struct {
	IfInState *string                               `json:"ifInState"`
	Create    map[string]json.RawMessage            `json:"create"`
	Update    map[string]map[string]json.RawMessage `json:"update"`
	Destroy   []string                              `json:"destroy"`
}

// setResult is an Email/set answer being built.
type setResult struct {
	created      map[string]map[string]any
	notCreated   map[string]any
	updated      map[string]any
	notUpdated   map[string]any
	destroyed    []string
	notDestroyed map[string]any
	touched      map[*folder]bool
}

func newSetResult() *setResult {
	return &setResult{created: map[string]map[string]any{}, notCreated: map[string]any{}, updated: map[string]any{},
		notUpdated: map[string]any{}, destroyed: []string{}, notDestroyed: map[string]any{}, touched: map[*folder]bool{}}
}

func (c *Conn) emailSet(ctx context.Context, x *exchange, raw json.RawMessage) (reply, error) {
	var args setArgs
	if err := decode(raw, &args); err != nil {
		return reply{}, err
	}
	oldState := stateString(c.tag, c.acct.seq)
	if args.IfInState != nil && *args.IfInState != oldState {
		return reply{}, methodErr("stateMismatch", "")
	}
	res, err := c.applySet(ctx, x, args)
	if err != nil {
		return reply{}, err
	}
	return reply{name: "Email/set", args: c.setAnswer(oldState, res)}, nil
}

func (c *Conn) setAnswer(oldState string, res *setResult) map[string]any {
	return map[string]any{"accountId": c.account, "oldState": oldState, "newState": stateString(c.tag, c.acct.seq),
		"created": res.created, "notCreated": res.notCreated, "updated": res.updated, "notUpdated": res.notUpdated,
		"destroyed": res.destroyed, "notDestroyed": res.notDestroyed}
}

// applySet does creates, then updates, then destroys (RFC 8620 5.3 order),
// then brings the folders it touched up to date so the change log, the
// new state and the next list all show the result.
func (c *Conn) applySet(ctx context.Context, x *exchange, args setArgs) (*setResult, error) {
	if err := c.listFolders(ctx, false); err != nil {
		return nil, err
	}
	res := newSetResult()
	keys := make([]string, 0, len(args.Create))
	for k := range args.Create {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := c.createEmail(ctx, x, k, args.Create[k], res); err != nil {
			return nil, err
		}
	}
	if len(args.Update) > 0 {
		if err := c.updateEmails(ctx, x, args.Update, res); err != nil {
			return nil, err
		}
	}
	if len(args.Destroy) > 0 {
		if err := c.destroyEmails(ctx, x, args.Destroy, res); err != nil {
			return nil, err
		}
	}
	for f := range res.touched {
		if f.msgs != nil {
			f.dirty = true
			if err := c.ensure(ctx, f); err != nil {
				return nil, err
			}
		} else {
			f.statusAt = time.Time{}
		}
	}
	// Created objects carry their conversation, now that the cache has them.
	idx := c.threadsNow()
	for _, obj := range res.created {
		if id, ok := obj["id"].(string); ok {
			if t := idx.of[id]; t != "" {
				obj["threadId"] = t
			} else {
				obj["threadId"] = threadFor("", id)
			}
		}
	}
	x.record(res.created)
	return res, nil
}

// targetFolder is the one folder a new message goes to.
func (c *Conn) targetFolder(x *exchange, ids map[string]bool) (*folder, bool) {
	var out *folder
	for id, on := range ids {
		if !on {
			continue
		}
		rid, _ := x.id(id)
		f := c.acct.folders[rid]
		if f == nil || out != nil {
			return nil, false
		}
		out = f
	}
	return out, out != nil
}

func (c *Conn) createEmail(ctx context.Context, x *exchange, key string, raw json.RawMessage, res *setResult) error {
	e, bad := parseCreate(raw)
	if len(bad) > 0 {
		res.notCreated[key] = map[string]any{"type": "invalidProperties", "properties": bad}
		return nil
	}
	f, ok := c.targetFolder(x, e.MailboxIDs)
	if !ok {
		res.notCreated[key] = setErr("invalidProperties", "a message goes into exactly one folder here")
		return nil
	}
	msg, msgID, err := c.buildMessage(ctx, e)
	if err != nil {
		if errors.Is(err, ErrBlobNotFound) {
			res.notCreated[key] = setErr("blobNotFound", err.Error())
			return nil
		}
		return err
	}
	when := time.Now()
	if e.ReceivedAt != nil {
		when = *e.ReceivedAt
	}
	uid, err := c.appendMessage(ctx, f, msg, e.Keywords, when, msgID)
	if err != nil {
		if isConnError(err) {
			return err
		}
		res.notCreated[key] = setErr("forbidden", err.Error())
		return nil
	}
	res.touched[f] = true
	id := emailRef{f.id, f.uidValidity, uid}.id()
	// The Message-ID too: a move gives the message another id, and by this
	// one it is found again (a reminder on what was just sent).
	res.created[key] = map[string]any{"id": id, "blobId": blobOf(id, ""), "size": len(msg), "messageId": []string{msgID}}
	return nil
}

// appendMessage stores a message and returns its UID: from APPENDUID, or
// found again by its Message-ID, which was made unique for this purpose.
func (c *Conn) appendMessage(ctx context.Context, f *folder, raw []byte, keywords map[string]bool, when time.Time, msgID string) (uint32, error) {
	var flags []imap.Flag
	for k, on := range keywords {
		if fl, ok := flagOf(k); ok && on {
			flags = append(flags, fl)
		}
	}
	var uid uint32
	err := c.withIMAP(ctx, func(l *link) error {
		cmd := l.c.Append(f.name, int64(len(raw)), &imap.AppendOptions{Flags: flags, Time: when})
		if _, err := cmd.Write(raw); err != nil {
			return err
		}
		if err := cmd.Close(); err != nil {
			return err
		}
		d, err := cmd.Wait()
		if err != nil {
			return err
		}
		if d != nil && d.UID != 0 {
			if f.uidValidity == 0 || d.UIDValidity == f.uidValidity || f.msgs == nil {
				if d.UIDValidity != 0 {
					f.uidValidity = d.UIDValidity
				}
				uid = uint32(d.UID)
				return nil
			}
		}
		if msgID == "" {
			return errors.New("the server did not say where it stored the message")
		}
		sel, err := l.selectFolder(f.name)
		if err != nil {
			return err
		}
		if f.msgs != nil && sel.UIDValidity != f.uidValidity {
			// The server numbered the folder anew: the cached messages go
			// with the old numbers.
			if err := c.sync(l, f); err != nil {
				return err
			}
		}
		f.uidValidity = sel.UIDValidity
		s, err := l.c.UIDSearch(&imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: "Message-ID", Value: msgID}}}, nil).Wait()
		if err != nil {
			return err
		}
		for _, r := range uidsIn(s) {
			uid = max(uid, uint32(r.Stop))
		}
		if uid == 0 {
			return errors.New("the stored message could not be found again")
		}
		return nil
	})
	return uid, err
}

// patch is one Email/set update, read: keywords to add and remove, and
// the folders the message should be in.
type patch struct {
	add, remove []imap.Flag
	folders     map[string]bool // nil: unchanged
}

func (c *Conn) readPatch(x *exchange, m *message, current string, p map[string]json.RawMessage) (*patch, string) {
	out := &patch{}
	setKW := func(k string, on bool) bool {
		fl, ok := flagOf(k)
		if !ok {
			return false
		}
		if on {
			out.add = append(out.add, fl)
		} else {
			out.remove = append(out.remove, fl)
		}
		return true
	}
	for k, v := range p {
		switch {
		case k == "keywords":
			var want map[string]bool
			if json.Unmarshal(v, &want) != nil {
				return nil, k
			}
			for kw := range m.keywords {
				if !want[kw] && !setKW(kw, false) {
					return nil, k
				}
			}
			for kw, on := range want {
				if on && !m.keywords[strings.ToLower(kw)] && !setKW(kw, true) {
					return nil, k
				}
			}
		case strings.HasPrefix(k, "keywords/"):
			on := string(v) == "true"
			if !on && string(v) != "null" && string(v) != "false" {
				return nil, k
			}
			if !setKW(unescape(k[len("keywords/"):]), on) {
				return nil, k
			}
		case k == "mailboxIds":
			var want map[string]bool
			if json.Unmarshal(v, &want) != nil {
				return nil, k
			}
			out.folders = map[string]bool{}
			for id, on := range want {
				if on {
					rid, _ := x.id(id)
					out.folders[rid] = true
				}
			}
		case strings.HasPrefix(k, "mailboxIds/"):
			if out.folders == nil {
				out.folders = map[string]bool{current: true}
			}
			rid, _ := x.id(unescape(k[len("mailboxIds/"):]))
			if string(v) == "true" {
				out.folders[rid] = true
			} else {
				delete(out.folders, rid)
			}
		default:
			return nil, k
		}
	}
	return out, ""
}

// unescape undoes JSON pointer escaping in a patch path.
func unescape(s string) string { return strings.NewReplacer("~1", "/", "~0", "~").Replace(s) }

type flagKey struct {
	f   *folder
	add bool
	fl  imap.Flag
}

type moveKey struct{ from, to *folder }

func (c *Conn) updateEmails(ctx context.Context, x *exchange, updates map[string]map[string]json.RawMessage, res *setResult) error {
	flagOps := map[flagKey][]string{}
	moves := map[moveKey][]string{}
	copies := map[moveKey][]string{}
	for rawID, p := range updates {
		id, _ := x.id(rawID)
		r, _ := parseEmailID(id)
		m, err := c.find(ctx, id)
		if err != nil {
			return err
		}
		f := c.acct.folders[r.folder]
		if m == nil || f == nil {
			res.notUpdated[rawID] = setErr("notFound", "")
			continue
		}
		pt, bad := c.readPatch(x, m, f.id, p)
		if pt == nil {
			res.notUpdated[rawID] = map[string]any{"type": "invalidPatch", "properties": []string{bad}}
			continue
		}
		var dest *folder
		var extra []*folder
		if pt.folders != nil {
			if len(pt.folders) == 0 {
				res.notUpdated[rawID] = setErr("invalidProperties", "a message must stay in a folder")
				continue
			}
			bad := false
			for fid := range pt.folders {
				tf := c.acct.folders[fid]
				switch {
				case tf == nil || !tf.selectable:
					bad = true
				case fid == f.id:
				case !pt.folders[f.id] && dest == nil:
					dest = tf
				default:
					extra = append(extra, tf)
				}
			}
			if bad || (dest != nil && len(extra) > 0) {
				res.notUpdated[rawID] = setErr("invalidProperties", "unknown folder, or more than one new folder")
				continue
			}
		}
		for _, fl := range pt.add {
			flagOps[flagKey{f, true, fl}] = append(flagOps[flagKey{f, true, fl}], id)
		}
		for _, fl := range pt.remove {
			flagOps[flagKey{f, false, fl}] = append(flagOps[flagKey{f, false, fl}], id)
		}
		for _, t := range extra {
			copies[moveKey{f, t}] = append(copies[moveKey{f, t}], id)
		}
		if dest != nil {
			moves[moveKey{f, dest}] = append(moves[moveKey{f, dest}], id)
		}
		res.updated[rawID] = nil
	}
	fail := func(ids []string, err error) {
		for _, id := range ids {
			delete(res.updated, id)
			res.notUpdated[id] = setErr("forbidden", err.Error())
		}
	}
	return c.withIMAP(ctx, func(l *link) error {
		for k, ids := range flagOps {
			op := imap.StoreFlagsDel
			if k.add {
				op = imap.StoreFlagsAdd
			}
			err := inFolder(l, k.f, func() error {
				return l.c.Store(uidsOf(ids), &imap.StoreFlags{Op: op, Silent: true, Flags: []imap.Flag{k.fl}}, nil).Close()
			})
			if err != nil {
				if isConnError(err) {
					return err
				}
				fail(ids, err)
			}
			res.touched[k.f] = true
		}
		for k, ids := range copies {
			err := inFolder(l, k.from, func() error { _, err := l.c.Copy(uidsOf(ids), k.to.name).Wait(); return err })
			if err != nil {
				if isConnError(err) {
					return err
				}
				fail(ids, err)
			}
			res.touched[k.to] = true
		}
		for k, ids := range moves {
			err := inFolder(l, k.from, func() error { return safeMove(l, uidsOf(ids), k.to.name) })
			if err != nil {
				if isConnError(err) {
					return err
				}
				fail(ids, err)
			}
			res.touched[k.from], res.touched[k.to] = true, true
		}
		return nil
	})
}

// inFolder runs fn with f selected.
func inFolder(l *link, f *folder, fn func() error) error {
	if l.selected != f.name {
		if _, err := l.selectFolder(f.name); err != nil {
			return err
		}
	}
	return fn()
}

// uidsOf is the UID set of email ids (all of one folder).
func uidsOf(ids []string) imap.UIDSet {
	var s imap.UIDSet
	for _, id := range ids {
		if r, ok := parseEmailID(id); ok {
			s.AddNum(imap.UID(r.uid))
		}
	}
	return s
}

// canExpungeExactly: UID EXPUNGE exists (UIDPLUS, or IMAP4rev2).
func canExpungeExactly(l *link) bool {
	return l.caps.Has(imap.CapUIDPlus) || l.caps.Has(imap.CapIMAP4rev2)
}

var errUnsafe = errors.New("this server can neither move nor remove exactly these messages (no MOVE or UIDPLUS); nothing was changed")

// safeMove moves exactly these UIDs: MOVE where offered, else COPY, flag
// \Deleted and UID EXPUNGE of the same UIDs.
func safeMove(l *link, uids imap.UIDSet, to string) error {
	if l.caps.Has(imap.CapMove) || l.caps.Has(imap.CapIMAP4rev2) {
		_, err := l.c.Move(uids, to).Wait()
		return err
	}
	if !canExpungeExactly(l) {
		return errUnsafe
	}
	if _, err := l.c.Copy(uids, to).Wait(); err != nil {
		return err
	}
	return expungeExactly(l, uids)
}

// expungeExactly removes exactly these UIDs from the selected folder.
func expungeExactly(l *link, uids imap.UIDSet) error {
	if !canExpungeExactly(l) {
		return errUnsafe
	}
	if err := l.c.Store(uids, &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close(); err != nil {
		return err
	}
	return l.c.UIDExpunge(uids).Close()
}

func (c *Conn) destroyEmails(ctx context.Context, x *exchange, ids []string, res *setResult) error {
	byFolder := map[*folder][]string{}
	for _, rawID := range ids {
		id, _ := x.id(rawID)
		r, ok := parseEmailID(id)
		f := c.acct.folders[r.folder]
		if !ok || f == nil {
			res.notDestroyed[rawID] = setErr("notFound", "")
			continue
		}
		if err := c.ensure(ctx, f); err != nil {
			return err
		}
		if c.lookup(id) == nil {
			res.notDestroyed[rawID] = setErr("notFound", "")
			continue
		}
		byFolder[f] = append(byFolder[f], id)
	}
	return c.withIMAP(ctx, func(l *link) error {
		for f, list := range byFolder {
			err := inFolder(l, f, func() error { return expungeExactly(l, uidsOf(list)) })
			if err != nil {
				if isConnError(err) {
					return err
				}
				for _, id := range list {
					res.notDestroyed[id] = setErr("forbidden", err.Error())
				}
				continue
			}
			res.destroyed = append(res.destroyed, list...)
			res.touched[f] = true
		}
		return nil
	})
}

// emailImport stores uploaded messages (or a message's own blob: snooze
// brings a message back to the top by importing it again with the time
// now, then removing the old copy by its id).
func (c *Conn) emailImport(ctx context.Context, x *exchange, raw json.RawMessage) (reply, error) {
	var args struct {
		Emails map[string]struct {
			BlobID     string          `json:"blobId"`
			MailboxIDs map[string]bool `json:"mailboxIds"`
			Keywords   map[string]bool `json:"keywords"`
			ReceivedAt *time.Time      `json:"receivedAt"`
		} `json:"emails"`
	}
	if err := decode(raw, &args); err != nil {
		return reply{}, err
	}
	if err := c.listFolders(ctx, false); err != nil {
		return reply{}, err
	}
	oldState := stateString(c.tag, c.acct.seq)
	res := newSetResult()
	for key, e := range args.Emails {
		f, ok := c.targetFolder(x, e.MailboxIDs)
		if !ok {
			res.notCreated[key] = setErr("invalidProperties", "a message goes into exactly one folder here")
			continue
		}
		blob, _ := x.id(e.BlobID)
		data, _, err := c.blobBytes(ctx, blob)
		if err != nil {
			res.notCreated[key] = setErr("blobNotFound", err.Error())
			continue
		}
		when := time.Now()
		if e.ReceivedAt != nil {
			when = *e.ReceivedAt
		}
		p := parseMessage(data)
		msgID := strings.Trim(p.header.Get("Message-Id"), "<> ")
		uid, err := c.appendMessage(ctx, f, data, e.Keywords, when, msgID)
		if err != nil {
			if isConnError(err) {
				return reply{}, err
			}
			res.notCreated[key] = setErr("forbidden", err.Error())
			continue
		}
		res.touched[f] = true
		id := emailRef{f.id, f.uidValidity, uid}.id()
		res.created[key] = map[string]any{"id": id, "blobId": blobOf(id, ""), "size": len(data)}
	}
	for f := range res.touched {
		if f.msgs != nil {
			f.dirty = true
			if err := c.ensure(ctx, f); err != nil {
				return reply{}, err
			}
		}
	}
	idx := c.threadsNow()
	for _, obj := range res.created {
		id := obj["id"].(string)
		obj["threadId"] = idx.of[id]
		if obj["threadId"] == "" {
			obj["threadId"] = threadFor("", id)
		}
	}
	x.record(res.created)
	return reply{name: "Email/import", args: map[string]any{"accountId": c.account, "oldState": oldState, "newState": stateString(c.tag, c.acct.seq),
		"created": res.created, "notCreated": res.notCreated}}, nil
}

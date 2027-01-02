package imapjmap

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
)

// The folder list is read again after this long, or after Mailbox/set.
const relistAfter = 60 * time.Second

// Role names a folder has on servers without SPECIAL-USE, matched on the
// last part of its name. Only used for a role no folder claims by
// SPECIAL-USE, and only for the first folder that matches: at the top, or
// else under INBOX, where some servers keep every folder.
var roleNames = map[string][]string{
	"sent":    {"sent", "sent items", "sent messages", "sent mail", "gesendet"},
	"drafts":  {"drafts", "draft", "entwürfe"},
	"trash":   {"trash", "deleted items", "deleted messages", "bin", "papierkorb"},
	"junk":    {"junk", "spam", "junk e-mail", "junk email", "bulk mail"},
	"archive": {"archive", "archives", "archiv"},
}

var specialUse = map[imap.MailboxAttr]string{
	imap.MailboxAttrSent:    "sent",
	imap.MailboxAttrDrafts:  "drafts",
	imap.MailboxAttrTrash:   "trash",
	imap.MailboxAttrJunk:    "junk",
	imap.MailboxAttrArchive: "archive",
	imap.MailboxAttrAll:     "all",
	imap.MailboxAttrFlagged: "flagged",
}

// listFolders reads the folder list when it is older than relistAfter.
// Folders keep their caches across lists (matched by id). Callers hold c.mu.
func (c *Conn) listFolders(ctx context.Context, force bool) error {
	a := c.acct
	if !force && len(a.folders) > 0 && time.Since(a.listedAt) < relistAfter {
		return nil
	}
	return c.withIMAP(ctx, func(l *link) error {
		opts := &imap.ListOptions{}
		if l.caps.Has(imap.CapSpecialUse) {
			opts.ReturnSpecialUse = true
		}
		list, err := l.c.List("", "*", opts).Collect()
		if err != nil {
			return err
		}
		next := map[string]*folder{}
		byName := map[string]string{}
		claimed := map[string]bool{}
		for i, d := range list {
			id := folderID(d.Mailbox)
			f := a.folders[id]
			if f == nil {
				f = &folder{id: id, name: d.Mailbox, fresh: len(a.folders) > 0}
			}
			f.selectable, f.role, f.sortOrder = true, "", i
			for _, at := range d.Attrs {
				if at == imap.MailboxAttrNoSelect || at == imap.MailboxAttrNonExistent {
					f.selectable = false
				}
				if r := specialUse[at]; r != "" && !claimed[r] {
					f.role, claimed[r] = r, true
				}
			}
			if strings.EqualFold(d.Mailbox, "INBOX") {
				f.role, claimed["inbox"] = "inbox", true
			}
			f.parent = ""
			if d.Delim != 0 {
				if i := strings.LastIndexByte(d.Mailbox, byte(d.Delim)); i > 0 {
					f.parent = folderID(d.Mailbox[:i])
				}
			}
			next[id] = f
			byName[d.Mailbox] = id
		}
		// Names, for the roles no folder took by SPECIAL-USE.
		names := make([]string, 0, len(byName))
		for n := range byName {
			names = append(names, n)
		}
		sort.Strings(names)
		for role, words := range roleNames {
			for _, parent := range []string{"", folderID("INBOX")} {
				for _, n := range names {
					f := next[byName[n]]
					if !claimed[role] && f.role == "" && f.parent == parent && f.selectable && contains(words, strings.ToLower(leaf(n))) {
						f.role, claimed[role] = role, true
					}
				}
			}
		}
		changed := len(next) != len(a.folders)
		for id, f := range a.folders {
			if next[id] == nil {
				// Removed or renamed: its messages' ids are gone with it.
				changed = true
				for uid := range f.msgs {
					a.note('d', emailRef{f.id, f.uidValidity, uid}.id())
				}
			}
		}
		if changed {
			a.seq++
			a.mboxSeq = a.seq
		}
		a.folders, a.listedAt = next, time.Now()
		return nil
	})
}

// leaf is the last part of a folder name ("[Gmail]/Sent Mail" -> "Sent Mail").
func leaf(name string) string {
	if i := strings.LastIndexAny(name, "/."); i >= 0 {
		return name[i+1:]
	}
	return name
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// counts brings a folder's message counts up to date: by syncing a
// cached folder (cheap when nothing changed), else by STATUS.
func (c *Conn) counts(ctx context.Context, f *folder) error {
	if !f.selectable {
		return nil
	}
	if f.msgs != nil {
		return c.ensure(ctx, f)
	}
	if time.Since(f.statusAt) < recheckAfter {
		return nil
	}
	return c.withIMAP(ctx, func(l *link) error {
		st, err := l.c.Status(f.name, &imap.StatusOptions{NumMessages: true, NumUnseen: true, UIDNext: true, UIDValidity: true}).Wait()
		if err != nil {
			return err
		}
		if st.NumMessages != nil {
			f.total = *st.NumMessages
		}
		if st.NumUnseen != nil {
			f.unseen = *st.NumUnseen
		}
		f.statusAt = time.Now()
		return nil
	})
}

// folderByRole finds a folder with the role.
func (a *account) folderByRole(role string) *folder {
	for _, f := range a.folders {
		if f.role == role {
			return f
		}
	}
	return nil
}

func (c *Conn) mailboxObject(f *folder) map[string]any {
	var parent any
	if f.parent != "" {
		if _, ok := c.acct.folders[f.parent]; ok {
			parent = f.parent
		}
	}
	var role any
	if f.role != "" {
		role = f.role
	}
	name := f.name
	if parent != nil {
		// After the parent's name and the server's own separator, not at the
		// last dot or slash: "Clients/acme.com" is "acme.com".
		name = f.name[len(c.acct.folders[f.parent].name)+1:]
	}
	if f.role == "inbox" {
		name = "Inbox"
	}
	rights := f.selectable
	return map[string]any{
		"id": f.id, "name": name, "parentId": parent, "role": role, "sortOrder": f.sortOrder,
		"totalEmails": f.total, "unreadEmails": f.unseen, "totalThreads": f.total, "unreadThreads": f.unseen,
		"isSubscribed": true,
		"myRights": map[string]bool{"mayReadItems": rights, "mayAddItems": rights, "mayRemoveItems": rights, "maySetSeen": rights,
			"maySetKeywords": rights, "mayCreateChild": true, "mayRename": f.role != "inbox", "mayDelete": f.role != "inbox", "maySubmit": false},
	}
}

func (c *Conn) mailboxGet(ctx context.Context, _ *exchange, raw json.RawMessage) (reply, error) {
	var args struct {
		IDs        []string `json:"ids"`
		Properties []string `json:"properties"`
	}
	if err := decode(raw, &args); err != nil {
		return reply{}, err
	}
	if err := c.listFolders(ctx, false); err != nil {
		return reply{}, err
	}
	want := c.sortedFolders()
	notFound := []string{}
	if args.IDs != nil {
		want = nil
		for _, id := range args.IDs {
			if f := c.acct.folders[id]; f != nil {
				want = append(want, f)
			} else {
				notFound = append(notFound, id)
			}
		}
	}
	list := []any{}
	for _, f := range want {
		if err := c.counts(ctx, f); err != nil {
			return reply{}, err
		}
		list = append(list, pick(c.mailboxObject(f), args.Properties))
	}
	return reply{name: "Mailbox/get", args: map[string]any{"accountId": c.account, "state": c.mailboxState(), "list": list, "notFound": notFound}}, nil
}

func (c *Conn) sortedFolders() []*folder {
	out := make([]*folder, 0, len(c.acct.folders))
	for _, f := range c.acct.folders {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].sortOrder < out[j].sortOrder })
	return out
}

func (c *Conn) mailboxState() string { return stateString(c.tag, c.acct.mboxSeq) }

// mailboxChanges answers coarsely: any change since the state lists every
// folder as updated, which is what clients do with it anyway (re-read).
func (c *Conn) mailboxChanges(ctx context.Context, _ *exchange, raw json.RawMessage) (reply, error) {
	var args struct {
		SinceState string `json:"sinceState"`
	}
	if err := decode(raw, &args); err != nil {
		return reply{}, err
	}
	since, ok := parseState(c.tag, args.SinceState)
	if !ok {
		return reply{}, methodErr("cannotCalculateChanges", "")
	}
	if err := c.refreshLoaded(ctx); err != nil {
		return reply{}, err
	}
	updated := []string{}
	if c.acct.mboxSeq > since {
		for _, f := range c.sortedFolders() {
			updated = append(updated, f.id)
		}
	}
	return reply{name: "Mailbox/changes", args: map[string]any{"accountId": c.account, "oldState": args.SinceState, "newState": c.mailboxState(),
		"hasMoreChanges": false, "created": []string{}, "updated": updated, "destroyed": []string{}, "updatedProperties": nil}}, nil
}

// mailboxSet creates, renames and removes folders. A role the server
// cannot store is left off; the web app finds its own folders (Snoozed,
// Scheduled) by name, and well-known names get their role from the list.
func (c *Conn) mailboxSet(ctx context.Context, x *exchange, raw json.RawMessage) (reply, error) {
	var args struct {
		Create map[string]struct {
			Name     string  `json:"name"`
			ParentID *string `json:"parentId"`
			Role     *string `json:"role"`
		} `json:"create"`
		Update  map[string]map[string]json.RawMessage `json:"update"`
		Destroy []string                              `json:"destroy"`
	}
	if err := decode(raw, &args); err != nil {
		return reply{}, err
	}
	if err := c.listFolders(ctx, false); err != nil {
		return reply{}, err
	}
	oldState := c.mailboxState()
	created := map[string]map[string]any{}
	notCreated := map[string]any{}
	updated := map[string]any{}
	notUpdated := map[string]any{}
	destroyed := []string{}
	notDestroyed := map[string]any{}
	// A folder goes only when it is empty, as the server counts it now: one
	// not looked at yet stood at 0 here, and an IMAP DELETE takes the mail
	// with the folder.
	for _, id := range args.Destroy {
		if f := c.acct.folders[id]; f != nil {
			f.statusAt, f.dirty = time.Time{}, f.msgs != nil
			if err := c.counts(ctx, f); err != nil {
				return reply{}, err
			}
		}
	}
	err := c.withIMAP(ctx, func(l *link) error {
		for key, m := range args.Create {
			name := strings.TrimSpace(m.Name)
			if name == "" || strings.ContainsAny(name, "/") {
				notCreated[key] = setErr("invalidProperties", "a folder needs a name without /")
				continue
			}
			if m.ParentID != nil && *m.ParentID != "" {
				pid, _ := x.id(*m.ParentID)
				p := c.acct.folders[pid]
				if p == nil {
					notCreated[key] = setErr("invalidProperties", "unknown parent")
					continue
				}
				name = p.name + c.delimiter(l) + name
			} else {
				name = l.topPrefix() + name
			}
			var opts *imap.CreateOptions
			if m.Role != nil && l.caps.Has(imap.CapCreateSpecialUse) {
				for at, r := range specialUse {
					if r == *m.Role {
						opts = &imap.CreateOptions{SpecialUse: []imap.MailboxAttr{at}}
					}
				}
			}
			if err := l.c.Create(name, opts).Wait(); err != nil {
				if isConnError(err) {
					return err
				}
				notCreated[key] = setErr("forbidden", err.Error())
				continue
			}
			created[key] = map[string]any{"id": folderID(name)}
		}
		for id, patch := range args.Update {
			f := c.acct.folders[id]
			if f == nil {
				notUpdated[id] = setErr("notFound", "")
				continue
			}
			var name string
			if v, ok := patch["name"]; ok && json.Unmarshal(v, &name) == nil && name != "" {
				target := name
				if f.parent != "" {
					if p := c.acct.folders[f.parent]; p != nil {
						target = p.name + c.delimiter(l) + name
					}
				}
				if err := l.c.Rename(f.name, target, nil).Wait(); err != nil {
					notUpdated[id] = setErr("forbidden", err.Error())
					continue
				}
			}
			updated[id] = nil
		}
		for _, id := range args.Destroy {
			f := c.acct.folders[id]
			switch {
			case f == nil:
				notDestroyed[id] = setErr("notFound", "")
			case f.role == "inbox":
				notDestroyed[id] = setErr("forbidden", "the Inbox stays")
			case f.total > 0:
				notDestroyed[id] = setErr("mailboxHasEmail", "")
			default:
				if err := l.c.Delete(f.name).Wait(); err != nil {
					notDestroyed[id] = setErr("forbidden", err.Error())
					continue
				}
				destroyed = append(destroyed, id)
			}
		}
		return nil
	})
	if err != nil {
		return reply{}, err
	}
	if err := c.listFolders(ctx, true); err != nil {
		return reply{}, err
	}
	x.record(created)
	return reply{name: "Mailbox/set", args: map[string]any{"accountId": c.account, "oldState": oldState, "newState": c.mailboxState(),
		"created": created, "notCreated": notCreated, "updated": updated, "notUpdated": notUpdated,
		"destroyed": destroyed, "notDestroyed": notDestroyed}}, nil
}

// topPrefix is what the server wants before the name of a folder that is in
// no other: "INBOX." where all are kept under INBOX, mostly nothing.
func (l *link) topPrefix() string {
	if l.caps.Has(imap.CapNamespace) {
		if ns, err := l.c.Namespace().Wait(); err == nil && len(ns.Personal) > 0 {
			return ns.Personal[0].Prefix
		}
	}
	return ""
}

// delimiter is the server's hierarchy separator.
func (c *Conn) delimiter(l *link) string {
	list, err := l.c.List("", "", nil).Collect()
	if err == nil && len(list) > 0 && list[0].Delim != 0 {
		return string(list[0].Delim)
	}
	return "/"
}

func setErr(typ, desc string) map[string]any {
	m := map[string]any{"type": typ}
	if desc != "" {
		m["description"] = desc
	}
	return m
}

// pick keeps only the asked properties (and always the id); nil asks for all.
func pick(obj map[string]any, props []string) map[string]any {
	if props == nil {
		return obj
	}
	out := map[string]any{"id": obj["id"]}
	for _, p := range props {
		if v, ok := obj[p]; ok {
			out[p] = v
		}
	}
	return out
}

package imapjmap

import (
	"context"
	"sort"
	"strings"
)

// Conversations, worked out by Hearth from the cached headers: messages
// that share a Message-ID through In-Reply-To or References belong
// together, across folders (a reply in Sent joins its question in the
// Inbox). A conversation is named after the root its oldest message
// points at, which stays put as replies arrive.
//
// Not used: Gmail's X-GM-THRID (go-imap cannot ask for it, and Gmail keeps
// References intact, so headers give the same conversations), IMAP
// THREAD (one folder at a time), and subjects (two strangers writing
// "Hello" are not a conversation; a message without references is a
// conversation of its own).

// threadIndex maps emails to conversations and back, over cached folders.
type threadIndex struct {
	of      map[string]string   // email id -> thread id
	members map[string][]string // thread id -> email ids, oldest first
}

// coreRoles are the folders a conversation is looked for in besides the
// one in view: replies live in Sent, drafts in Drafts, older parts in
// Archive. Trash, Junk and Gmail's All Mail are not loaded for this.
var coreRoles = []string{"inbox", "sent", "drafts", "archive"}

// loadCore makes sure the core folders are cached, so conversations are
// whole. Callers hold c.mu.
func (c *Conn) loadCore(ctx context.Context) error {
	if err := c.listFolders(ctx, false); err != nil {
		return err
	}
	for _, r := range coreRoles {
		if f := c.acct.folderByRole(r); f != nil {
			if err := c.ensure(ctx, f); err != nil {
				return err
			}
		}
	}
	return nil
}

// threadsNow is the index for the cache as it is, rebuilt after changes.
func (c *Conn) threadsNow() *threadIndex {
	a := c.acct
	if a.threads != nil && a.threadGen == a.gen {
		return a.threads
	}
	type item struct {
		id   string
		m    *message
		root string
		all  bool // in Gmail's All Mail: a second copy of mail elsewhere
	}
	var items []item
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(x, y string) {
		if _, ok := parent[x]; !ok {
			parent[x] = x
		}
		if _, ok := parent[y]; !ok {
			parent[y] = y
		}
		rx, ry := find(x), find(y)
		if rx != ry {
			parent[rx] = ry
		}
	}
	for _, f := range a.folders {
		for uid, m := range f.msgs {
			if m.deleted {
				continue
			}
			id := emailRef{f.id, f.uidValidity, uid}.id()
			keys := idsOf(m)
			it := item{id: id, m: m, all: f.role == "all"}
			if len(keys) > 0 {
				it.root = keys[0]
				for _, k := range keys {
					union(keys[0], k)
				}
			}
			items = append(items, it)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].m.received.Equal(items[j].m.received) {
			return items[i].m.received.Before(items[j].m.received)
		}
		return items[i].id < items[j].id
	})
	// The oldest message of each group names it.
	name := map[string]string{}
	idx := &threadIndex{of: map[string]string{}, members: map[string][]string{}}
	seenInThread := map[string]map[string]bool{}
	for _, it := range items {
		var tid string
		if it.root == "" {
			tid = threadFor("", it.id)
		} else {
			g := find(it.root)
			if name[g] == "" {
				name[g] = threadFor(it.root, it.id)
			}
			tid = name[g]
		}
		idx.of[it.id] = tid
		// A copy in All Mail of a message already in the conversation is
		// left out, so it does not show twice.
		mid := strings.ToLower(it.m.messageID)
		if it.all && mid != "" && seenInThread[tid][mid] {
			continue
		}
		if seenInThread[tid] == nil {
			seenInThread[tid] = map[string]bool{}
		}
		if mid != "" {
			seenInThread[tid][mid] = true
		}
		idx.members[tid] = append(idx.members[tid], it.id)
	}
	a.threads, a.threadGen = idx, a.gen
	return idx
}

// idsOf is a message's own Message-ID and those it refers to, root first.
func idsOf(m *message) []string {
	var out []string
	add := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" {
			out = append(out, s)
		}
	}
	for _, r := range m.references {
		add(r)
	}
	for _, r := range m.inReplyTo {
		add(r)
	}
	add(m.messageID)
	return out
}

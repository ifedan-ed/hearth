package mailsrc

// Reading messages for the index in batches.
//
// The index reads one document per job (index.Source Load), and reads it
// twice: once to index it, then again to see whether it changed while it
// was read (internal/index jobs.go, indexNow). Fetched one by one, a
// mailbox of n messages cost 2n JMAP requests on its first pass (measured
// 2026-12-05: 307 messages, 615 Email/get). They all go out on the
// person's own sign-in, whose requests the mail server limits (Hearth
// Mail: 1,000 a minute per account) and shares with their Mail screen,
// their phone and Hearth's watcher: indexing a large mailbox held all of
// them at the limit (the browser tests saw the watcher's checks refused
// and new-mail notices late).
//
// So the ids the source queues are remembered per mailbox (want), and a
// Load that has to ask the server takes up to readBatch of them in one
// Email/get. What comes back is kept a short while (got), which answers
// the other messages' jobs and the index's second read. A message a later
// change destroyed is dropped from both, so it is asked for again and
// found gone. Memory only, per instance: an instance that did not queue
// a message reads it in a batch of its own, as before.

import (
	"sync"
	"time"

	"hearth/internal/jmap"
)

const (
	// readBatch is how many messages one Email/get reads (each body at
	// most getEmails' 20 kB).
	readBatch = 50
	// keepFor is how long a read message waits for its job: the lane
	// runs two jobs at a time, so a batch is used within seconds.
	keepFor = 10 * time.Minute
	// maxKept bounds the messages held at once (a few MB at most).
	maxKept = 500
	// maxWanted bounds the ids remembered per mailbox; the oldest go
	// first and are then read alone, which is only slower.
	maxWanted = 20000
)

// batches is the source's memory of messages queued and read.
type batches struct {
	mu sync.Mutex
	// want: per mailbox, ids queued and not yet read, oldest first;
	// wanted says which of them still count (taken and dropped ids stay
	// in the slice until they reach its front).
	want   map[int64][]string
	wanted map[int64]map[string]bool
	// got: messages read, by mailbox and id; order is got's keys oldest
	// first, for keepFor and maxKept.
	got   map[keptKey]kept
	order []keptKey
}

type keptKey struct {
	account int64
	id      string
}

type kept struct {
	email jmap.Email
	at    time.Time
}

func newBatches() *batches {
	return &batches{want: map[int64][]string{}, wanted: map[int64]map[string]bool{}, got: map[keptKey]kept{}}
}

// queued remembers ids just queued for the index. Call it before the jobs
// are queued, so the first job already finds its neighbours.
func (b *batches) queued(account int64, ids []string) {
	if len(ids) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	set := b.wanted[account]
	if set == nil {
		set = map[string]bool{}
		b.wanted[account] = set
	}
	for _, id := range ids {
		if !set[id] {
			set[id] = true
			b.want[account] = append(b.want[account], id)
		}
	}
	for len(set) > maxWanted {
		b.popLocked(account)
	}
}

// popLocked takes the oldest id still wanted ("" when none).
func (b *batches) popLocked(account int64) string {
	list, set := b.want[account], b.wanted[account]
	for len(list) > 0 {
		id := list[0]
		list = list[1:]
		if set[id] {
			delete(set, id)
			b.want[account] = list
			return id
		}
	}
	delete(b.want, account)
	delete(b.wanted, account)
	return ""
}

// take is the batch to read for id: id itself and the oldest ids still
// wanted after it, up to readBatch, no longer wanted from now on.
func (b *batches) take(account int64, id string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []string{id}
	if set := b.wanted[account]; set != nil {
		delete(set, id)
	}
	for len(out) < readBatch {
		next := b.popLocked(account)
		if next == "" {
			break
		}
		out = append(out, next)
	}
	return out
}

// keep holds messages just read.
func (b *batches) keep(account int64, emails []jmap.Email) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	for _, e := range emails {
		k := keptKey{account, e.ID}
		if _, ok := b.got[k]; !ok {
			b.order = append(b.order, k)
		}
		b.got[k] = kept{email: e, at: now}
	}
	// Oldest first out: past their time, or beyond maxKept.
	for len(b.order) > 0 {
		k := b.order[0]
		g, ok := b.got[k]
		if ok && len(b.got) <= maxKept && now.Sub(g.at) < keepFor {
			break
		}
		b.order = b.order[1:]
		delete(b.got, k)
	}
}

// read is a message held, if it is and is not past keepFor.
func (b *batches) read(account int64, id string) (jmap.Email, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	g, ok := b.got[keptKey{account, id}]
	if !ok || time.Since(g.at) >= keepFor {
		return jmap.Email{}, false
	}
	return g.email, true
}

// drop forgets messages destroyed on the server.
func (b *batches) drop(account int64, ids []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	set := b.wanted[account]
	for _, id := range ids {
		delete(set, id)
		delete(b.got, keptKey{account, id})
	}
}

// forget drops everything of a mailbox (removed, or read again from the
// start).
func (b *batches) forget(account int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.want, account)
	delete(b.wanted, account)
	for k := range b.got {
		if k.account == account {
			delete(b.got, k)
		}
	}
}

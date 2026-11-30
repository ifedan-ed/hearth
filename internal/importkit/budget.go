package importkit

import "sync"

// Budget is --max-bytes. Items are let through in a fixed order, each
// reserving its bytes before it starts (more later if it finds it needs
// more, as a file's earlier versions), so the copy stops at the first
// item that would pass the limit, never past it; what is left is counted
// for the report. A run with a limit is finished by running it again.
type Budget struct {
	mu        sync.Mutex
	limit     int64 // 0: none
	used      int64
	stopped   bool
	leftItems int
	leftBytes int64
}

// NewBudget is a budget of limit bytes (0: no limit).
func NewBudget(limit int64) *Budget { return &Budget{limit: limit} }

// Take reserves n bytes; false once the limit would be passed (and from
// then on for every item, so the copy stops cleanly at one point).
func (b *Budget) Take(n int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped || (b.limit > 0 && b.used+n > b.limit) {
		b.stopped = true
		return false
	}
	b.used += n
	return true
}

// More reserves n more bytes for an item already let through: refused
// only if they would pass the limit, not because a later item has
// meanwhile stopped the copy.
func (b *Budget) More(n int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit > 0 && b.used+n > b.limit {
		b.stopped = true
		return false
	}
	b.used += n
	return true
}

// Leave counts an item not copied because of the limit, giving back what
// it had reserved.
func (b *Budget) Leave(reserved, size int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used -= reserved
	b.leftItems++
	b.leftBytes += size
}

// Result is whether the limit stopped the copy, and what it left.
func (b *Budget) Result() (stopped bool, items int, bytes int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stopped, b.leftItems, b.leftBytes
}

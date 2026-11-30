package reader

import (
	"container/list"
	"sync"
)

// cache keeps recently opened books, so turning a page does not unpack the
// whole EPUB again. It is only a speed-up: each instance has its own, and a
// book missing from it is opened anew. The budget is in bytes of the
// books' files (each holds its zip in memory); the least recently used
// book goes first.
type cache struct {
	mu     sync.Mutex
	budget int64
	used   int64
	order  *list.List // of *cached, most recent at the front
	byKey  map[bookKey]*list.Element
}

// bookKey names one version of a file: a new etag is a new book.
type bookKey struct {
	id   int64
	etag string
}

type cached struct {
	key  bookKey
	book *Book
}

func newCache(budget int64) *cache {
	return &cache{budget: budget, order: list.New(), byKey: map[bookKey]*list.Element{}}
}

func (c *cache) get(k bookKey) *Book {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.byKey[k]; ok {
		c.order.MoveToFront(e)
		return e.Value.(*cached).book
	}
	return nil
}

func (c *cache) put(k bookKey, b *Book) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.byKey[k]; ok || b.size > c.budget {
		return
	}
	c.byKey[k] = c.order.PushFront(&cached{key: k, book: b})
	c.used += b.size
	for c.used > c.budget {
		last := c.order.Back()
		v := last.Value.(*cached)
		c.order.Remove(last)
		delete(c.byKey, v.key)
		c.used -= v.book.size
	}
}

// byFile is the cached book of a file (any version), or nil.
func (c *cache) byFile(id int64) *Book {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.byKey {
		if k.id == id {
			return e.Value.(*cached).book
		}
	}
	return nil
}

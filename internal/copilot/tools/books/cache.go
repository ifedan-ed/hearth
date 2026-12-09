package books

import (
	"container/list"
	"sync"

	"hearth/internal/booktext"
)

// The index's pages of the books searched, folded for matching
// (booktext.Book), kept in memory so a book's second search reads
// nothing: a 4,500-page textbook is about 60 MB, and the least recently
// searched goes first past cacheBudget.
const cacheBudget = 256 << 20

// cacheKey is a version of a file, and the last page taken from the
// index (more once the index holds more of it).
type cacheKey struct {
	id   int64
	etag string
	last int
}

type cached struct {
	key  cacheKey
	book *booktext.Book
}

type pageCache struct {
	mu    sync.Mutex
	used  int64
	order *list.List // of *cached, most recently used first
	byKey map[cacheKey]*list.Element
}

func newPageCache() *pageCache {
	return &pageCache{order: list.New(), byKey: map[cacheKey]*list.Element{}}
}

func (c *pageCache) get(k cacheKey) *booktext.Book {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.byKey[k]; ok {
		c.order.MoveToFront(e)
		return e.Value.(*cached).book
	}
	return nil
}

// put keeps a book, dropping other versions of the file and then the
// least recently used past the budget (never the one just put).
func (c *pageCache) put(k cacheKey, b *booktext.Book) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for kk, e := range c.byKey {
		if kk.id == k.id {
			c.drop(e)
		}
	}
	c.byKey[k] = c.order.PushFront(&cached{key: k, book: b})
	c.used += b.Size
	for c.used > cacheBudget && c.order.Len() > 1 {
		c.drop(c.order.Back())
	}
}

func (c *pageCache) drop(e *list.Element) {
	v := e.Value.(*cached)
	c.order.Remove(e)
	delete(c.byKey, v.key)
	c.used -= v.book.Size
}

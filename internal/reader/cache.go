package reader

import (
	"container/list"
	"strconv"
	"sync"

	"golang.org/x/sync/singleflight"
)

// cache keeps recently opened books, so turning a page does not unpack the
// whole EPUB again. It is only a speed-up: each instance has its own, and a
// book missing from it is opened anew. The budget is in bytes of the
// books' files (each holds its zip in memory) and of the text of those
// searched (grow); the least recently used book goes first.
type cache struct {
	mu     sync.Mutex
	budget int64
	used   int64
	order  *list.List // of *cached, most recent at the front
	byKey  map[bookKey]*list.Element
	// reading is the books being read now, each once however many ask (a
	// chapter's pictures are many requests at the same time).
	reading singleflight.Group
}

// bookKey names one version of a file: a new etag is a new book.
type bookKey struct {
	id   int64
	etag string
}

type cached struct {
	key  bookKey
	book *Book
	size int64
}

func newCache(budget int64) *cache {
	return &cache{budget: budget, order: list.New(), byKey: map[bookKey]*list.Element{}}
}

// open is the cached book, or the one read gives, which is then cached.
func (c *cache) open(k bookKey, read func() (*Book, error)) (*Book, error) {
	if b := c.get(k); b != nil {
		return b, nil
	}
	b, err, _ := c.reading.Do(strconv.FormatInt(k.id, 10)+" "+k.etag, func() (any, error) {
		if b := c.get(k); b != nil {
			return b, nil // read since it was looked for
		}
		b, err := read()
		if err == nil {
			c.put(k, b)
		}
		return b, err
	})
	if err != nil {
		return nil, err
	}
	return b.(*Book), nil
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
	c.byKey[k] = c.order.PushFront(&cached{key: k, book: b, size: b.size})
	c.used += b.size
	c.trim()
}

// grow counts the text a search has added to a book since it was put.
func (c *cache) grow(k bookKey, b *Book) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.byKey[k]
	if !ok || e.Value.(*cached).book != b {
		return
	}
	v, size := e.Value.(*cached), b.size+b.text.size
	c.used += size - v.size
	v.size = size
	c.trim()
}

// trim lets the least recently used books go until the rest fit. The
// caller holds mu.
func (c *cache) trim() {
	for c.used > c.budget {
		last := c.order.Back()
		v := last.Value.(*cached)
		c.order.Remove(last)
		delete(c.byKey, v.key)
		c.used -= v.size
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

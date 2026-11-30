package notes

import (
	"container/list"
	"sync"

	"hearth/internal/notes/doc"
)

// fileCache keeps the last page files read, parsed (doc.File: the
// document and its source map), by file id and etag, so a save starts
// from the parse its page's opening made instead of reading the file
// whole again: a 5,000-block page takes tens of milliseconds to parse.
// An etag names one content exactly, so an entry is never stale; it is
// only dropped, least recently used first, when the cache holds more
// than its budget of source bytes. Per process: another instance simply
// parses once.
type fileCache struct {
	mu     sync.Mutex
	budget int
	size   int
	order  *list.List // of *cached, most recent first
	byKey  map[cacheKey]*list.Element
}

type cacheKey struct {
	file int64
	etag string
}

type cached struct {
	key  cacheKey
	file *doc.File
}

// cacheBudget is the source bytes the cache holds (its parsed trees are
// some tens of times that; 32 MB of Markdown is many open pages).
const cacheBudget = 32 << 20

func newFileCache(budget int) *fileCache {
	return &fileCache{budget: budget, order: list.New(), byKey: map[cacheKey]*list.Element{}}
}

// get is the parsed file of this content, if kept.
func (c *fileCache) get(file int64, etag string) *doc.File {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.byKey[cacheKey{file, etag}]; ok {
		c.order.MoveToFront(el)
		return el.Value.(*cached).file
	}
	return nil
}

// put keeps a parsed file (one content per file: an older etag goes).
func (c *fileCache) put(file int64, etag string, f *doc.File) {
	n := len(f.Source())
	if n > c.budget/4 {
		return // a page this large would push out everything else
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for el := c.order.Front(); el != nil; el = el.Next() {
		if e := el.Value.(*cached); e.key.file == file {
			c.drop(el)
			break
		}
	}
	k := cacheKey{file, etag}
	c.byKey[k] = c.order.PushFront(&cached{key: k, file: f})
	c.size += n
	for c.size > c.budget && c.order.Len() > 0 {
		c.drop(c.order.Back())
	}
}

func (c *fileCache) drop(el *list.Element) {
	e := el.Value.(*cached)
	c.order.Remove(el)
	delete(c.byKey, e.key)
	c.size -= len(e.file.Source())
}

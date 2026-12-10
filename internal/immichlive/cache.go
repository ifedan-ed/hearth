package immichlive

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

// Cache keeps Immich's thumbnails and previews on the web process's
// disk, least recently used dropped first past a total size
// (PHOTOS_IMMICH_CACHE_MB). A picture is cached under its owner's
// Hearth id, its Immich id, its size and its ThumbHash (which Immich
// changes when the picture changes), so an entry is only ever served to
// the person whose request brought it, and a changed picture is a new
// entry. It is a cache only: lost, it is fetched again; it is left out
// of backups (it is not on the file store).
type Cache struct {
	dir string
	max int64

	mu   sync.Mutex
	size int64
	ll   *list.List // front: used most recently
	m    map[string]*list.Element
}

type entry struct {
	key  string
	size int64
}

// NewCache opens (or makes) the cache in dir, holding at most maxBytes;
// what is there from before is taken in, oldest first.
func NewCache(dir string, maxBytes int64) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	c := &Cache{dir: dir, max: maxBytes, ll: list.New(), m: map[string]*list.Element{}}
	type found struct {
		key  string
		size int64
		mod  time.Time
	}
	var all []found
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if filepath.Ext(p) == ".tmp" {
			_ = os.Remove(p)
			return nil
		}
		if info, err := d.Info(); err == nil {
			all = append(all, found{d.Name(), info.Size(), info.ModTime()})
		}
		return nil
	})
	sort.Slice(all, func(i, j int) bool { return all[i].mod.Before(all[j].mod) })
	for _, f := range all {
		c.m[f.key] = c.ll.PushFront(&entry{f.key, f.size})
		c.size += f.size
	}
	c.mu.Lock()
	c.evict()
	c.mu.Unlock()
	return c, nil
}

// cacheKey names one picture of one person.
func cacheKey(user int64, asset, size, version string) string {
	h := sha256.Sum256([]byte(strconv.FormatInt(user, 10) + "\x00" + asset + "\x00" + size + "\x00" + version))
	return hex.EncodeToString(h[:])
}

func (c *Cache) path(key string) string { return filepath.Join(c.dir, key[:2], key) }

// Get reads a picture and its type.
func (c *Cache) Get(key string) (data []byte, mime string, ok bool) {
	if c == nil {
		return nil, "", false
	}
	c.mu.Lock()
	el, ok := c.m[key]
	if ok {
		c.ll.MoveToFront(el)
	}
	c.mu.Unlock()
	if !ok {
		return nil, "", false
	}
	b, err := os.ReadFile(c.path(key))
	if err != nil || len(b) < 1 || int(b[0])+1 > len(b) {
		c.drop(key)
		return nil, "", false
	}
	return b[1+int(b[0]):], string(b[1 : 1+int(b[0])]), true
}

// Put keeps a picture (its type first, in the file).
func (c *Cache) Put(key, mime string, data []byte) {
	if c == nil || len(mime) > 255 || int64(len(data)) > c.max/8 {
		return
	}
	p := c.path(key)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	buf := make([]byte, 0, 1+len(mime)+len(data))
	buf = append(append(append(buf, byte(len(mime))), mime...), data...)
	tmp := p + "." + strconv.FormatInt(time.Now().UnixNano(), 36) + ".tmp"
	if err := os.WriteFile(tmp, buf, 0o600); err != nil {
		_ = os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.m[key]; ok {
		c.size -= el.Value.(*entry).size
		c.ll.Remove(el)
	}
	c.m[key] = c.ll.PushFront(&entry{key, int64(len(buf))})
	c.size += int64(len(buf))
	c.evict()
}

// evict drops the least recently used entries past the limit (c.mu held).
func (c *Cache) evict() {
	for c.size > c.max {
		el := c.ll.Back()
		if el == nil {
			return
		}
		e := el.Value.(*entry)
		c.ll.Remove(el)
		delete(c.m, e.key)
		c.size -= e.size
		_ = os.Remove(c.path(e.key))
	}
}

func (c *Cache) drop(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.m[key]; ok {
		c.size -= el.Value.(*entry).size
		c.ll.Remove(el)
		delete(c.m, key)
	}
	_ = os.Remove(c.path(key))
}

// Size is what the cache holds now, in bytes.
func (c *Cache) Size() int64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.size
}

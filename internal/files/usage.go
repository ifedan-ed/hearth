package files

import (
	"context"
	"slices"
	"sync"

	"hearth/internal/db/store"
)

// KindUse is how much of one's own storage one kind of file takes: Home's
// storage meter draws one segment per kind.
type KindUse struct {
	Kind  string `json:"kind" enum:"pictures,video,audio,documents,other"`
	Files int64  `json:"files"`
	Bytes int64  `json:"bytes"`
}

// usageKinds is the order the kinds are answered in (the meter's order),
// so the web app draws them without sorting. Which media type counts as
// which kind is the query's to say (StorageUsageByKind).
var usageKinds = []string{"pictures", "video", "audio", "documents", "other"}

// usageCacheMax bounds the cache: one entry per person who opened Home
// since the server started is small, and past this it starts again.
const usageCacheMax = 4096

// usageCache keeps a storage's use by kind with the version it was read
// at (the storage's feed head, which moves with every change a sync
// client sees, sizes included). Adding the files up reads every row of
// the person's files; reading the version is one row. So Home pays the
// sum once after each change, not on every load, and needs no running
// totals kept by triggers in the files' write path, whose lock order
// (feed.go) a trigger's own row locks would have to join.
type usageCache struct {
	mu   sync.Mutex
	byKS map[string]usageEntry
}

type usageEntry struct {
	version string
	kinds   []KindUse
}

func (c *usageCache) get(key, version string) ([]KindUse, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.byKS[key]
	if !ok || e.version != version {
		return nil, false
	}
	return slices.Clone(e.kinds), true
}

func (c *usageCache) put(key, version string, kinds []KindUse) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byKS == nil || len(c.byKS) >= usageCacheMax {
		c.byKS = map[string]usageEntry{}
	}
	c.byKS[key] = usageEntry{version: version, kinds: slices.Clone(kinds)}
}

// UsageByKind is what one's own files take, kind by kind, every kind
// present (zero when one has none) in usageKinds' order. Shares and team
// folders are not counted: they are not one's own storage, as in
// QuotaOf. The sum is kept per storage version (usageCache); a storage
// with no feed head yet (nothing ever written) is summed each time,
// which costs nothing for an empty storage.
func (s *Service) UsageByKind(ctx context.Context, userID int64) ([]KindUse, error) {
	key := homeKey(userID)
	q := store.New(s.pool)
	version, err := q.StorageVersion(ctx, key)
	if err != nil {
		return nil, err
	}
	if version != "" {
		if kinds, ok := s.usage.get(key, version); ok {
			return kinds, nil
		}
	}
	rows, err := q.StorageUsageByKind(ctx, key)
	if err != nil {
		return nil, err
	}
	out := make([]KindUse, len(usageKinds))
	for i, k := range usageKinds {
		out[i].Kind = k
	}
	for _, r := range rows {
		if i := slices.Index(usageKinds, r.Kind); i >= 0 {
			out[i].Files, out[i].Bytes = r.Files, r.Bytes
		}
	}
	if version != "" {
		s.usage.put(key, version, out)
	}
	return out, nil
}

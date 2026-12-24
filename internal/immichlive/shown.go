package immichlive

// Which of a person's pictures may be opened by address. Hearth shows only
// the timeline's pictures: never a locked, archived, hidden or trashed one.
// The lists ask for no others, and every route that hands out a picture's
// bytes checks the id it is given here (Allowed), since a key can read
// archived and hidden pictures too.
//
// Asking Immich about each thumbnail would double what a timeline costs
// it, so the ids its own answers gave (a month, a search, a picture's
// details) are remembered for a short while, and only an id not among them
// is asked about, once. Memory only: lost, it is asked again.

import (
	"context"
	"sync"
	"time"
)

// How old an answer may be. A picture archived in Immich a moment ago can
// still be opened by address for that long.
const (
	// smallTime is for thumbnails, asked for by the hundred.
	smallTime = 15 * time.Minute
	// fullTime is for previews, originals and videos: long enough for the
	// pieces of a video being played.
	fullTime = time.Minute
)

// maxShown bounds the ids remembered for one person: two generations of
// it, the older dropped when the younger is full.
const maxShown = 20_000

// shownIDs are the ids one connection's answers gave, and when. The zero
// value is ready; nil remembers nothing (a client outside the service).
type shownIDs struct {
	mu         sync.Mutex
	young, old map[string]int64 // id -> unix nanoseconds
	used       time.Time
}

func (s *shownIDs) add(ids ...string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.used = time.Now()
	at := s.used.UnixNano()
	for _, id := range ids {
		if len(s.young) >= maxShown {
			s.old, s.young = s.young, nil
		}
		if s.young == nil {
			s.young = map[string]int64{}
		}
		s.young[id] = at
	}
}

func (s *shownIDs) remove(ids ...string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		delete(s.young, id)
		delete(s.old, id)
	}
}

// has reports whether id was given within age.
func (s *shownIDs) has(id string, age time.Duration) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	at, ok := s.young[id]
	if !ok {
		at, ok = s.old[id]
	}
	return ok && time.Since(time.Unix(0, at)) < age
}

// state is what decides whether an asset is shown, in Immich's answers.
type state struct {
	Visibility string `json:"visibility"`
	IsTrashed  bool   `json:"isTrashed"`
}

// noted is whether an asset just read is shown, remembered either way.
func (c *Client) noted(id string, s state) bool {
	if s.Visibility != shown || s.IsTrashed {
		c.shownIDs.remove(id)
		return false
	}
	c.shownIDs.add(id)
	return true
}

// Allowed is nil when an asset may be opened, ErrNotFound when it is not
// one Hearth shows; Immich is asked only when it did not say so within age.
func (c *Client) Allowed(ctx context.Context, id string, age time.Duration) error {
	if c.shownIDs.has(id, age) {
		return nil
	}
	var s state
	if err := c.get(ctx, "/api/assets/"+id, nil, &s); err != nil {
		return err
	}
	if !c.noted(id, s) {
		return ErrNotFound
	}
	return nil
}

// ageOf is how old an answer may be for a picture of this size.
func ageOf(size string) time.Duration {
	if size == "thumbnail" {
		return smallTime
	}
	return fullTime
}

// shownOf is the memory for a person's connection. It outlives the client,
// which is made anew every connTTL, and starts empty for another address or
// account of Immich's. (s.mu is held.)
func (s *Service) shownOf(user int64, url, account string) *shownIDs {
	k := shownKey{user, url, account}
	m := s.shown[k]
	if m == nil {
		// What no one used for longer than an answer lasts says nothing.
		for other, o := range s.shown {
			o.mu.Lock()
			idle := time.Since(o.used) > smallTime
			o.mu.Unlock()
			if idle {
				delete(s.shown, other)
			}
		}
		m = &shownIDs{used: time.Now()}
		s.shown[k] = m
	}
	return m
}

type shownKey struct {
	user         int64
	url, account string
}

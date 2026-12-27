package files

import (
	"context"
	"time"

	"hearth/internal/db/store"
)

const (
	// firstLookWait is how long a folder's list waits for what other
	// servers share in it and nobody has opened yet.
	firstLookWait = 700 * time.Millisecond
	// firstLookTime is how long such a server has to answer after that.
	firstLookTime = 30 * time.Second
	// firstLookAgain is how long one that did not is left alone.
	firstLookAgain = 15 * time.Second
)

// look is one being asked for. Once done is closed, seen says whether it
// was there.
type look struct {
	done chan struct{}
	seen bool
}

// firstLooks gives the shares of other servers among ms that were seen
// before, as they were then, by storage key: a list asks nobody for those.
// It asks for the others, all at once, and gives the keys of those still
// unknown after firstLookWait. The asking goes on without the list, so that
// a slow server's share is there the next time.
func (s *Service) firstLooks(ctx context.Context, u User, ms []*mount) (known map[string]store.FsEntry, unknown map[string]bool, err error) {
	known, unknown = map[string]store.FsEntry{}, map[string]bool{}
	asked := map[string]*look{}
	for _, m := range ms {
		if m.remoteID == 0 {
			continue
		}
		e, err := s.entry(ctx, m.key, m.root)
		if err != nil {
			return nil, nil, err
		}
		if e == nil {
			asked[m.key] = s.firstLook(ctx, u, m)
		} else {
			known[m.key] = *e
		}
	}
	wait := time.NewTimer(firstLookWait)
	defer wait.Stop()
	over := false
	for key, l := range asked {
		if !over {
			select {
			case <-l.done:
			case <-wait.C:
				over = true
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		}
		select {
		case <-l.done:
			unknown[key] = !l.seen
		default:
			unknown[key] = true
		}
	}
	return known, unknown, nil
}

// firstLook asks for one, unless that is going on or just failed.
func (s *Service) firstLook(ctx context.Context, u User, m *mount) *look {
	s.lookMu.Lock()
	defer s.lookMu.Unlock()
	if l := s.looks[m.key]; l != nil {
		return l
	}
	l := &look{done: make(chan struct{})}
	if s.looks == nil {
		s.looks = map[string]*look{}
	}
	s.looks[m.key] = l
	forget := func() {
		s.lookMu.Lock()
		defer s.lookMu.Unlock()
		delete(s.looks, m.key)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), firstLookTime)
		defer cancel()
		defer close(l.done)
		if _, err := s.Stat(ctx, u, "/"+m.point); err != nil {
			s.log.WarnContext(ctx, "mount unavailable", "mount", m.key, "err", err)
			time.AfterFunc(firstLookAgain, forget)
			return
		}
		l.seen = true
		forget()
	}()
	return l
}

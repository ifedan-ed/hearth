package typstpkg

import "time"

// LookNowForTest lets the next use check the index file at once, instead
// of after indexLook.
func (s *Service) LookNowForTest() {
	s.mu.Lock()
	s.lookedAt = time.Time{}
	s.mu.Unlock()
}

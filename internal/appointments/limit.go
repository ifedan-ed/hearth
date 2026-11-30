package appointments

// The one control on the public forms: each link takes at most
// publink.Limit submissions in publink.Window (publink/limit.go says why
// it is the only one).

// The limiter itself is shared with every public page
// (internal/publink); Appointments counts under its own name.

import "context"

// allowed asks the limiter; a limiter that cannot answer lets the
// submission through (the forms stay usable when Valkey hiccups).
func (s *Service) allowed(ctx context.Context, key string) bool {
	if s.limit == nil {
		return true
	}
	ok, err := s.limit.Allow(ctx, key)
	if err != nil {
		s.log.WarnContext(ctx, "appointments limit not checked", "err", err)
		return true
	}
	return ok
}

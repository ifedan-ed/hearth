package conferenceauth

import (
	"context"

	"hearth/internal/conferenceapi"
)

// Registered checks a saved registration against this server's OAuth app,
// without loading either credential. Grant readers must separately check
// the connection, provider, owner and status in the same database read.
func (s *Service) Registered(provider conferenceapi.Provider, registration string) bool {
	if s == nil || registration == "" {
		return false
	}
	r, ok := s.regs[provider]
	return ok && r.id == registration
}

// Connected counts, per provider, the active members whose meeting
// account is connected through this server's app registration (a row
// left from an earlier registration no longer works, so it is not
// counted). Administration, Meetings; counts only, no credential read.
func (s *Service) Connected(ctx context.Context) (map[conferenceapi.Provider]int64, error) {
	rows, err := s.q.ConferenceCounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[conferenceapi.Provider]int64, len(s.regs))
	for _, r := range rows {
		if p := conferenceapi.Provider(r.Provider); s.Registered(p, r.Registration) {
			out[p] += r.People
		}
	}
	return out, nil
}

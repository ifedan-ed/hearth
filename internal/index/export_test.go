package index

import "context"

// RaceOn is raceOn for the package's outside tests (stream_test.go),
// whose memory budget the race detector would distort.
const RaceOn = raceOn

// SetBookChars sets the bound on a paged document's text for a test
// (bookChars) and gives the way back.
func SetBookChars(n int) (restore func()) {
	was := bookChars
	bookChars = n
	return func() { bookChars = was }
}

// QueueOldReads runs the backfill's step for texts of an older reader of
// pages (queueOldReads) and gives the refs it queued to read again.
func QueueOldReads(ctx context.Context, s *Service) ([]string, error) {
	refs, _, err := s.oldReads(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(refs))
	for i, r := range refs {
		out[i] = r.Ref
	}
	return out, s.Queue(ctx, refs, Later)
}

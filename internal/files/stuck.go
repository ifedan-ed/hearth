package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"hearth/internal/files/intent"
	"hearth/internal/files/section"
)

// SettleCommand is the command that lists and settles operations recovery
// cannot finish; the log and the 503 of such an operation name it, so the
// person who reads either knows where to go (docs/sync-server.md 12).
const SettleCommand = "hearth sync intents"

// StuckIntent is an operation recovery could not finish, as `hearth sync
// intents` lists it: what it was doing, where, why it stopped, and its
// body, which holds the paths in the primary store a person looks at.
type StuckIntent struct {
	ID      int64           `json:"id"`
	Kind    string          `json:"kind"`
	Created time.Time       `json:"created"`
	Places  []string        `json:"places"`
	Reason  string          `json:"reason"`
	Body    json.RawMessage `json:"body"`
}

// StuckIntents tries once more to finish every unfinished operation, as
// the minute's recovery does, and gives those that still cannot be
// finished with the reason. Operations running right now (their places
// held) are left out: they are not stuck.
func (s *Service) StuckIntents(ctx context.Context) ([]StuckIntent, error) {
	all, err := intent.All(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	out := []StuckIntent{}
	for _, it := range all {
		err := s.finish(ctx, it, false)
		if err == nil || errors.Is(err, section.ErrBusy) {
			continue
		}
		st := StuckIntent{ID: it.ID, Kind: string(it.Kind), Created: it.Created, Reason: err.Error(), Body: it.Body}
		for _, p := range it.Places() {
			st.Places = append(st.Places, p.Key+":"+p.Path)
		}
		out = append(out, st)
	}
	return out, nil
}

// ErrNoIntent: the intent named is not there (finished meanwhile, or a
// wrong number).
var ErrNoIntent = errors.New("no such unfinished operation: it may have been finished meanwhile")

// SettleIntent settles one stuck operation by hand. Without drop it tries
// to finish it again, waiting for its places: for after a person has put
// right what stopped it (the storage back, or a hand-made file at its old
// place taken away). With drop it gives the operation up: for after a
// person has put the bytes back where the operation's rows still say they
// are (docs/sync-server.md 12); the intent is deleted under a hold of its
// places, so never under a running operation. Its staged bytes, if any,
// are then taken by the daily sweep.
func (s *Service) SettleIntent(ctx context.Context, id int64, drop bool) error {
	it, ok, err := intent.Get(ctx, s.pool, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNoIntent
	}
	if !drop {
		return s.finish(ctx, it, true)
	}
	err = s.sections.Try(ctx, farSet(section.Set{Excl: it.Places()}), func(sh *section.Hold) error {
		gone, err := intent.Delete(ctx, sh.Conn(), id)
		if err != nil {
			return err
		}
		if !gone {
			return ErrNoIntent
		}
		s.log.WarnContext(ctx, "files: an unfinished operation was given up by hand", "intent", id, "kind", it.Kind, "places", it.Places())
		return nil
	})
	if errors.Is(err, section.ErrBusy) {
		return fmt.Errorf("intent %d: its places are held by a running operation; try again", id)
	}
	return err
}

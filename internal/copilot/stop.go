package copilot

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/kv"
)

// Stopping a run. A turn runs inside the request that started it, so
// closing that request (the Stop button in the tab that sent it, or the
// tab going away) ends it at once, as before. Stop is for everything
// else: another tab or the phone stopping an answer it did not start, on
// whichever instance runs it. Each instance keeps the runs it is running
// (their cancel functions); a stop cancels the local one directly and is
// also published on one Valkey channel, which every instance listens to
// (Run), so the instance running it cancels it there. What the model had
// written is kept, and the run is marked stopped.

// stopChannel carries the ids of runs to stop.
const stopChannel = kv.Prefix + "copilot:stop"

// stopper is an instance's running runs.
type stopper struct {
	mu   sync.Mutex
	runs map[int64]context.CancelCauseFunc
	kv   valkey.Client // nil: this instance alone (tests)
	log  *slog.Logger
}

// errStopped is why a stopped run's context ended.
var errStopped = context.Canceled

func newStopper(c valkey.Client, log *slog.Logger) *stopper {
	return &stopper{runs: map[int64]context.CancelCauseFunc{}, kv: c, log: log}
}

// track runs a run under a context its stop cancels; done forgets it.
func (st *stopper) track(ctx context.Context, run int64) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	st.mu.Lock()
	st.runs[run] = cancel
	st.mu.Unlock()
	return ctx, func() {
		st.mu.Lock()
		delete(st.runs, run)
		st.mu.Unlock()
		cancel(nil)
	}
}

// local stops a run if this instance runs it.
func (st *stopper) local(run int64) bool {
	st.mu.Lock()
	cancel, ok := st.runs[run]
	st.mu.Unlock()
	if ok {
		cancel(errStopped)
	}
	return ok
}

// stop ends a run wherever it runs.
func (st *stopper) stop(ctx context.Context, run int64) error {
	if st.local(run) || st.kv == nil {
		return nil
	}
	return st.kv.Do(ctx, st.kv.B().Publish().Channel(stopChannel).Message(strconv.FormatInt(run, 10)).Build()).Error()
}

// listen stops the runs other instances were asked to stop, until ctx
// ends, subscribing again after a lost connection.
func (st *stopper) listen(ctx context.Context) {
	if st.kv == nil {
		return
	}
	for ctx.Err() == nil {
		err := st.kv.Receive(ctx, st.kv.B().Subscribe().Channel(stopChannel).Build(), func(m valkey.PubSubMessage) {
			if run, err := strconv.ParseInt(m.Message, 10, 64); err == nil {
				st.local(run)
			}
		})
		if ctx.Err() != nil {
			return
		}
		st.log.Warn("copilot: stop channel lost; subscribing again", "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

// Run listens for stops asked on other instances until ctx ends (started
// once per instance, beside the event stream: cmd/hearth serve).
func (s *Service) Run(ctx context.Context) { s.stops.listen(ctx) }

// Stop stops the runs answering in one of a person's chats (none running:
// nothing to do).
func (s *Service) Stop(ctx context.Context, userID, chatID int64) error {
	if _, err := s.chatOf(ctx, userID, chatID); err != nil {
		return err
	}
	runs, err := s.q.RunningCopilotRuns(ctx, chatID)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if err := s.stops.stop(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

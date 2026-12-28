package main

import (
	"context"
	"log/slog"
	"time"
)

// A session is one phone caller, from the moment LiveKit's SIP service
// puts them in their waiting room until they hang up or are hung up on
// (docs/plans/talk-livekit.md, "Phone dial-in"). It asks for the PIN,
// sends it to Hearth, knocks for the caller while they wait in the
// meeting's lobby, and once let in carries their voice into the meeting's
// call and the call back to them (Line.Bridge). Hearth decides everything
// (the PIN, the tries, who is let in); the session only speaks and
// listens, so it is written against two small interfaces and tested
// without LiveKit or Hearth (session_test.go).

// Line is the caller's waiting room as a session uses it.
type Line interface {
	// Say starts a prompt (queued after one playing); the channel closes
	// when it has been played.
	Say(p Prompt) <-chan struct{}
	// Keys are the caller's keypad presses: 0-9, * and #.
	Keys() <-chan byte
	// Gone closes when the caller has hung up.
	Gone() <-chan struct{}
	// Bridge joins the meeting's call as the caller and carries the audio
	// both ways until the call's connection ends, when the channel closes.
	Bridge(ctx context.Context, j Join) (<-chan struct{}, error)
	// Speak puts the caller's voice into the call again, after a host of it
	// muted them.
	Speak()
	// Hangup ends the phone call.
	Hangup(ctx context.Context)
}

// Hearth is what the session asks Hearth (hearth.go).
type Hearth interface {
	Pin(ctx context.Context, c Caller, pin string) (Reply, error)
	Wait(ctx context.Context, c Caller) (Reply, error)
}

// Caller names a caller to Hearth: their waiting room, the identity and
// name LiveKit's SIP service gave them (a hash of the number, "Phone"
// and its last four digits).
type Caller struct {
	Room     string `json:"room"`
	Identity string `json:"identity"`
	Name     string `json:"name"`
}

// Reply is Hearth's answer about a caller (internal/talk dialin.go,
// DialInReply).
type Reply struct {
	State string `json:"state"`
	Join  *Join  `json:"join,omitempty"`
}

// Join is the meeting's call to join as the caller's guest: the token
// Hearth minted (its URL is the browsers'; the agent uses its own).
type Join struct {
	Token string `json:"token"`
}

// Hearth's states (internal/talk dialin.go).
const (
	stateWrong   = "wrong"
	stateBlocked = "blocked"
	stateWaiting = "waiting"
	stateIn      = "in"
	stateRefused = "refused"
	stateEnded   = "ended"
)

// Timing is how long a session waits for what; Timings are the real
// ones, tests use shorter.
type Timing struct {
	// Again: no key for this long, and the PIN prompt is said again.
	Again time.Duration
	// PinFor: no PIN sent for this long since the call came in, and the
	// session says goodbye.
	PinFor time.Duration
	// Knock: how often the session knocks for a waiting caller (Hearth
	// forgets a knock not repeated within 20 s).
	Knock time.Duration
	// Remind: how often a waiting caller hears that they are waiting.
	Remind time.Duration
	// Failures: Hearth not answering this many times in a row ends the
	// call.
	Failures int
}

// Timings are the session's timings in service.
var Timings = Timing{Again: 20 * time.Second, PinFor: 2 * time.Minute, Knock: 2 * time.Second, Remind: time.Minute, Failures: 5}

// maxPin bounds what is collected before #: PINs are nine digits.
const maxPin = 16

// maxJoins bounds how often one caller joins the call: the first time and
// again after a connection lost.
const maxJoins = 5

// Session is one caller's.
type Session struct {
	Caller Caller
	Line   Line
	Hearth Hearth
	Timing Timing
	Log    *slog.Logger
}

// Run takes the caller from the PIN to the call, and returns when the
// call is over for them.
func (s *Session) Run(ctx context.Context) {
	reply, ok := s.pin(ctx)
	if !ok {
		return
	}
	for joins := 0; ; {
		switch reply.State {
		case stateWaiting:
			if reply, ok = s.wait(ctx); !ok {
				return
			}
		case stateIn:
			// A call that keeps dropping is not joined for ever.
			if joins++; joins > maxJoins {
				s.end(ctx, "trouble")
				return
			}
			if reply, ok = s.inCall(ctx, reply); !ok {
				return
			}
		default:
			s.end(ctx, reply.State)
			return
		}
	}
}

// pin asks for the PIN until Hearth takes one (or says the caller may
// not try again), the caller hangs up, or the time for it is up. The
// prompt can be interrupted: keys pressed while it plays count.
func (s *Session) pin(ctx context.Context) (Reply, bool) {
	s.Line.Say(PromptWelcome)
	again := time.NewTimer(s.Timing.Again)
	defer again.Stop()
	limit := time.NewTimer(s.Timing.PinFor)
	defer limit.Stop()
	keyed := ""
	for {
		select {
		case <-ctx.Done():
			return Reply{}, false
		case <-s.Line.Gone():
			return Reply{}, false
		case <-limit.C:
			s.end(ctx, "nopin")
			return Reply{}, false
		case <-again.C:
			s.Line.Say(PromptWelcome)
			again.Reset(s.Timing.Again)
		case k := <-s.Line.Keys():
			again.Reset(s.Timing.Again)
			switch {
			case k == '*':
				keyed = ""
			case k == '#' && keyed == "":
			case k == '#':
				r, err := s.Hearth.Pin(ctx, s.Caller, keyed)
				keyed = ""
				if err != nil {
					s.Log.Warn("dialin: PIN not checked", "err", err)
					s.end(ctx, "trouble")
					return Reply{}, false
				}
				if r.State == stateWrong {
					s.Line.Say(PromptWrong)
					continue
				}
				return r, true
			case k >= '0' && k <= '9' && len(keyed) < maxPin:
				keyed += string(k)
			}
		}
	}
}

// wait knocks for the caller in the meeting's lobby until they are let
// in, turned away, or the meeting ends; they hear now and then that they
// are waiting.
func (s *Session) wait(ctx context.Context) (Reply, bool) {
	s.Line.Say(PromptWaiting)
	knock := time.NewTicker(s.Timing.Knock)
	defer knock.Stop()
	remind := time.NewTicker(s.Timing.Remind)
	defer remind.Stop()
	failed := 0
	for {
		select {
		case <-ctx.Done():
			return Reply{}, false
		case <-s.Line.Gone():
			return Reply{}, false
		case <-remind.C:
			s.Line.Say(PromptStillWaiting)
		case <-knock.C:
			r, err := s.Hearth.Wait(ctx, s.Caller)
			if err != nil {
				if failed++; failed >= s.Timing.Failures {
					s.Log.Warn("dialin: Hearth not answering a knock", "err", err)
					s.end(ctx, "trouble")
					return Reply{}, false
				}
				continue
			}
			failed = 0
			if r.State != stateWaiting {
				return r, true
			}
		}
	}
}

// inCall carries the caller in the meeting's call (Line.Bridge) until they hang up or
// the call's connection ends; then Hearth is asked again, so a call cut
// by a passing fault is joined again, and one that is over ends here too.
func (s *Session) inCall(ctx context.Context, r Reply) (Reply, bool) {
	if r.Join == nil {
		s.end(ctx, "trouble")
		return Reply{}, false
	}
	over, err := s.Line.Bridge(ctx, *r.Join)
	if err != nil {
		s.Log.Warn("dialin: the call not joined", "err", err)
		s.end(ctx, "trouble")
		return Reply{}, false
	}
	// *6 is a phone's way to speak again after a host muted it.
	last := byte(0)
	for on := true; on; {
		select {
		case <-ctx.Done():
			return Reply{}, false
		case <-s.Line.Gone():
			return Reply{}, false
		case <-over:
			on = false
		case k := <-s.Line.Keys():
			if last == '*' && k == '6' {
				s.Line.Speak()
			}
			last = k
		}
	}
	next, err := s.Hearth.Wait(ctx, s.Caller)
	if err != nil {
		s.end(ctx, "trouble")
		return Reply{}, false
	}
	if next.State == stateWaiting {
		// Taken out of the call, but the meeting goes on: the call is
		// over for this caller.
		next.State = stateEnded
	}
	return next, true
}

// end says why the call ends, waits for it to be heard, and hangs up.
func (s *Session) end(ctx context.Context, why string) {
	p, ok := endings[why]
	if !ok {
		p = PromptTrouble
	}
	select {
	case <-s.Line.Say(p):
	case <-s.Line.Gone():
		return
	case <-ctx.Done():
	}
	s.Line.Hangup(context.WithoutCancel(ctx))
}

// endings are what the caller hears before Hearth's dial-in hangs up.
var endings = map[string]Prompt{
	stateBlocked: PromptBlocked,
	stateRefused: PromptRefused,
	stateEnded:   PromptEnded,
	"nopin":      PromptNoPin,
	"trouble":    PromptTrouble,
}

package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// A session against a fake waiting room and a fake Hearth: what the
// caller hears, what Hearth is asked, and when the call is hung up.

// fakeLine records the prompts said and whether the call was hung up; its
// keys are fed by the test, its prompts play at once.
type fakeLine struct {
	mu      sync.Mutex
	said    []Prompt
	hung    bool
	keys    chan byte
	gone    chan struct{}
	bridged int
	spoke   int
	// over: the bridge's end, closed by the test.
	over chan struct{}
}

func newFakeLine() *fakeLine {
	return &fakeLine{keys: make(chan byte, 64), gone: make(chan struct{}), over: make(chan struct{})}
}

func (l *fakeLine) Say(p Prompt) <-chan struct{} {
	l.mu.Lock()
	l.said = append(l.said, p)
	l.mu.Unlock()
	c := make(chan struct{})
	close(c)
	return c
}
func (l *fakeLine) Keys() <-chan byte     { return l.keys }
func (l *fakeLine) Gone() <-chan struct{} { return l.gone }
func (l *fakeLine) Bridge(ctx context.Context, j Join) (<-chan struct{}, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if j.Token == "" {
		return nil, errors.New("no token")
	}
	l.bridged++
	return l.over, nil
}
func (l *fakeLine) Speak() {
	l.mu.Lock()
	l.spoke++
	l.mu.Unlock()
}
func (l *fakeLine) Hangup(context.Context) {
	l.mu.Lock()
	l.hung = true
	l.mu.Unlock()
}
func (l *fakeLine) press(s string) {
	for i := range len(s) {
		l.keys <- s[i]
	}
}
func (l *fakeLine) prompts() []Prompt {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.said)
}

// fakeHearth takes the PIN "123456789", and answers knocks from a list
// (the last one repeated).
type fakeHearth struct {
	mu    sync.Mutex
	pins  []string
	pin   Reply
	waits []Reply
	knock int
}

func (h *fakeHearth) Pin(_ context.Context, c Caller, pin string) (Reply, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pins = append(h.pins, pin)
	if pin != "123456789" {
		return Reply{State: stateWrong}, nil
	}
	return h.pin, nil
}

func (h *fakeHearth) Wait(context.Context, Caller) (Reply, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.waits[min(h.knock, len(h.waits)-1)]
	h.knock++
	if r.State == "" {
		return Reply{}, errors.New("Hearth down")
	}
	return r, nil
}

var fast = Timing{Again: 50 * time.Millisecond, PinFor: 2 * time.Second, Knock: 5 * time.Millisecond, Remind: time.Hour, Failures: 3}

func run(t *testing.T, l *fakeLine, h *fakeHearth, tm Timing) chan struct{} {
	t.Helper()
	done := make(chan struct{})
	s := &Session{Caller: Caller{Room: "hearth-dial_0001_x", Identity: "sip_ab", Name: "Phone 0001"}, Line: l, Hearth: h, Timing: tm,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	go func() { s.Run(context.Background()); close(done) }()
	return done
}

func finished(t *testing.T, done chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the session did not end")
	}
}

// A wrong PIN is said to be wrong and the caller tries again; * starts
// over; # alone is nothing; the right PIN waits in the lobby, is let in,
// and the call carries on until the caller hangs up (never hung up on).
func TestSessionPinWaitIn(t *testing.T) {
	l, h := newFakeLine(), &fakeHearth{pin: Reply{State: stateWaiting}, waits: []Reply{{State: stateWaiting}, {State: stateIn, Join: &Join{Token: "t"}}}}
	done := run(t, l, h, fast)
	l.press("#000#12*123456789#")
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		l.mu.Lock()
		b := l.bridged
		l.mu.Unlock()
		if b == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not bridged: %v %+v", l.prompts(), h.pins)
		}
	}
	close(l.gone)
	finished(t, done)
	if !slices.Equal(h.pins, []string{"000", "123456789"}) {
		t.Errorf("PINs sent: %q", h.pins)
	}
	p := l.prompts()
	if !slices.Contains(p, PromptWrong) || !slices.Contains(p, PromptWaiting) || p[0] != PromptWelcome {
		t.Errorf("heard: %v", p)
	}
	if l.hung {
		t.Error("hung up on a caller who hung up")
	}
}

// In the call *6 lets the caller speak again; no other key does anything.
func TestSessionSpeaksAgain(t *testing.T) {
	l := newFakeLine()
	h := &fakeHearth{pin: Reply{State: stateIn, Join: &Join{Token: "t"}}, waits: []Reply{{State: stateEnded}}}
	done := run(t, l, h, fast)
	l.press("123456789#16*16*6")
	for deadline := time.Now().Add(3 * time.Second); len(l.keys) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("keys not read")
		}
	}
	close(l.over)
	finished(t, done)
	if l.spoke != 1 {
		t.Errorf("spoke %d times", l.spoke)
	}
}

// What ends a call: no tries left, turned away, the meeting over, Hearth
// not answering; each heard, then hung up.
func TestSessionEndings(t *testing.T) {
	for _, c := range []struct {
		name  string
		h     *fakeHearth
		heard Prompt
	}{
		{"blocked", &fakeHearth{pin: Reply{State: stateBlocked}}, PromptBlocked},
		{"refused", &fakeHearth{pin: Reply{State: stateWaiting}, waits: []Reply{{State: stateWaiting}, {State: stateRefused}}}, PromptRefused},
		{"ended", &fakeHearth{pin: Reply{State: stateEnded}}, PromptEnded},
		{"down", &fakeHearth{pin: Reply{State: stateWaiting}, waits: []Reply{{}}}, PromptTrouble},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newFakeLine()
			done := run(t, l, c.h, fast)
			l.press("123456789#")
			finished(t, done)
			p := l.prompts()
			if p[len(p)-1] != c.heard || !l.hung {
				t.Errorf("heard %v, hung up %v", p, l.hung)
			}
		})
	}
}

// No key: the prompt is said again; no PIN in time: goodbye.
func TestSessionNoPin(t *testing.T) {
	l := newFakeLine()
	tm := fast
	tm.PinFor = 300 * time.Millisecond
	done := run(t, l, &fakeHearth{}, tm)
	finished(t, done)
	p := l.prompts()
	if len(p) < 3 || p[1] != PromptWelcome || p[len(p)-1] != PromptNoPin || !l.hung {
		t.Errorf("heard %v, hung up %v", p, l.hung)
	}
}

// The call's connection ending: Hearth is asked again; still let in is
// joined again, over (the meeting ended) is said and hung up.
func TestSessionRejoins(t *testing.T) {
	l := newFakeLine()
	h := &fakeHearth{pin: Reply{State: stateIn, Join: &Join{Token: "t"}}, waits: []Reply{{State: stateIn, Join: &Join{Token: "t"}}, {State: stateEnded}}}
	done := run(t, l, h, fast)
	l.press("123456789#")
	for i := 0; i < 2; i++ {
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			l.mu.Lock()
			b := l.bridged
			l.mu.Unlock()
			if b == i+1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("bridged %d times, want %d", b, i+1)
			}
		}
		l.mu.Lock()
		close(l.over)
		l.over = make(chan struct{})
		l.mu.Unlock()
	}
	finished(t, done)
	p := l.prompts()
	if p[len(p)-1] != PromptEnded || !l.hung {
		t.Errorf("heard %v, hung up %v", p, l.hung)
	}
}

// Every prompt is in the program and is Opus that plays for a while.
func TestPromptsLoad(t *testing.T) {
	clips, err := LoadClips()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range allPrompts {
		if d := Length(clips[p]); d < 500*time.Millisecond || d > 15*time.Second {
			t.Errorf("%s plays %v", p, d)
		}
	}
}

// The player sends a prompt's frames in order, closes its channel when
// done, then silence; stop releases whoever waits.
func TestPlayer(t *testing.T) {
	var p player
	a := []Frame{{Data: []byte{1}, Dur: 20 * time.Millisecond}, {Data: []byte{2}, Dur: 20 * time.Millisecond}}
	done := p.say(a)
	if f := p.next(); f.Data[0] != 1 {
		t.Fatal(f)
	}
	select {
	case <-done:
		t.Fatal("done early")
	default:
	}
	if f := p.next(); f.Data[0] != 2 {
		t.Fatal(f)
	}
	<-done
	if f := p.next(); f.Data[0] != silence.Data[0] {
		t.Fatal("not silence", f)
	}
	waiting := p.say(a)
	p.stop()
	<-waiting
}

// A request to Hearth is signed as LiveKit signs its webhooks: a token of
// the key pair, for a short while, whose sha256 claim is the body's.
func TestSignBody(t *testing.T) {
	c := Config{Key: "k", Secret: "a test secret of thirty-two characters or more"}
	body := []byte(`{"room":"hearth-dial_0001_x"}`)
	auth, err := c.signBody(body)
	if err != nil {
		t.Fatal(err)
	}
	var cl claims
	if _, err := jwt.ParseWithClaims(auth, &cl, func(*jwt.Token) (any, error) { return []byte(c.Secret), nil }, jwt.WithIssuer("k"), jwt.WithExpirationRequired()); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	if cl.Sha256 != base64.StdEncoding.EncodeToString(sum[:]) || cl.ExpiresAt.After(time.Now().Add(2*time.Minute)) {
		t.Errorf("claims: %+v", cl)
	}
}

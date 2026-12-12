package main

import (
	"context"
	"sync"
	"time"

	"github.com/pion/webrtc/v4/pkg/media"
)

// player is the waiting room's speaker: LiveKit's SDK asks it for the
// next Opus packet every 20 ms or so (it paces by each packet's length),
// and it gives the prompts queued by Say in turn, then silence. Silence
// is sent rather than nothing so the track's clock never jumps: the SIP
// service plays what it gets, and a gap of minutes would read as packets
// arriving late.
type player struct {
	mu    sync.Mutex
	queue []playing
	// cur is the prompt playing, at frame i.
	cur *playing
	i   int
}

type playing struct {
	frames []Frame
	done   chan struct{}
}

// silence is one 20 ms Opus packet of silence (a CELT full-band frame
// that decodes to nothing), sent between prompts.
var silence = Frame{Data: []byte{0xf8, 0xff, 0xfe}, Dur: 20 * time.Millisecond}

// say queues a prompt; the channel closes once it has been sent.
func (p *player) say(frames []Frame) <-chan struct{} {
	done := make(chan struct{})
	if len(frames) == 0 {
		close(done)
		return done
	}
	p.mu.Lock()
	p.queue = append(p.queue, playing{frames: frames, done: done})
	p.mu.Unlock()
	return done
}

// next is the packet to send now.
func (p *player) next() Frame {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur == nil && len(p.queue) > 0 {
		p.cur, p.queue, p.i = &p.queue[0], p.queue[1:], 0
	}
	if p.cur == nil {
		return silence
	}
	f := p.cur.frames[p.i]
	if p.i++; p.i == len(p.cur.frames) {
		close(p.cur.done)
		p.cur = nil
	}
	return f
}

// stop drops what is queued and playing, closing their channels (the
// caller left: nobody waits to hear the rest).
func (p *player) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur != nil {
		close(p.cur.done)
		p.cur = nil
	}
	for _, q := range p.queue {
		close(q.done)
	}
	p.queue = nil
}

// NextSample, OnBind, OnUnbind and Close make the player the SDK's
// SampleProvider.
func (p *player) NextSample(ctx context.Context) (media.Sample, error) {
	f := p.next()
	return media.Sample{Data: f.Data, Duration: f.Dur}, nil
}

func (p *player) OnBind() error   { return nil }
func (p *player) OnUnbind() error { return nil }
func (p *player) Close() error    { p.stop(); return nil }

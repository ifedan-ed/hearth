package events

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"hearth/internal/kv"
	"hearth/internal/testenv"
)

// Two hubs on one Valkey stand for two instances: an event published on
// one reaches a tab on the other.
func TestAcrossInstances(t *testing.T) {
	c := testenv.Valkey(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Each instance has its own connection (one client shares one
	// subscription between its users).
	c2, err := kv.Open(ctx, os.Getenv("TEST_VALKEY_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	a, b := NewHub(c, slog.Default()), NewHub(c2, slog.Default())
	go a.Run(ctx)
	go b.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for n, err := a.Subscribers(ctx); n < 2; n, err = a.Subscribers(ctx) {
		if err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("hubs never subscribed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	tab1 := b.Subscribe(1, "s1")
	tab2 := b.Subscribe(1, "s2")
	other := a.Subscribe(2, "s3")
	defer b.Unsubscribe(tab1)
	defer b.Unsubscribe(tab2)
	defer a.Unsubscribe(other)

	if err := a.Publish(ctx, []int64{1}, nil, Notification, map[string]int{"id": 5}); err != nil {
		t.Fatal(err)
	}
	for _, tab := range []*Sub{tab1, tab2} {
		select {
		case ev := <-tab.C:
			if ev.Type != Notification || string(ev.Data) != `{"id":5}` {
				t.Fatalf("got %+v", ev)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("event did not arrive")
		}
	}
	// Aimed at one session: only that tab hears it.
	_ = a.Publish(ctx, []int64{1}, []string{"s2"}, SessionEnded, nil)
	select {
	case ev := <-tab2.C:
		if ev.Type != SessionEnded {
			t.Fatal(ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("session event did not arrive")
	}
	select {
	case ev := <-tab1.C:
		t.Fatalf("other tab got %+v", ev)
	case ev := <-other.C:
		t.Fatalf("other person got %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestSlowTabIsDropped(t *testing.T) {
	h := NewHub(nil, slog.Default())
	s := h.Subscribe(1, "x")
	for i := 0; i < 40; i++ {
		h.deliver(`{"u":[1],"type":"ping"}`)
	}
	n := 0
	for range s.C {
		n++
	}
	if n != 32 {
		t.Fatalf("got %d events before close, want the buffer's 32", n)
	}
	h.Unsubscribe(s) // closing twice is safe
}

// A lost subscription: once it is back, the streams that were open end
// (their clients reconnect, get their hello and read again what they
// show), and new streams hear events as before.
func TestStreamsEndOnceTheSubscriptionIsBack(t *testing.T) {
	c := testenv.Valkey(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// A connection of its own: killing pubsub clients must not touch the
	// test's other users of the shared client.
	own, err := kv.Open(ctx, os.Getenv("TEST_VALKEY_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	h := NewHub(own, slog.Default())
	go h.Run(ctx)
	subscribed := func() {
		deadline := time.Now().Add(5 * time.Second)
		for n, _ := h.Subscribers(ctx); n < 1; n, _ = h.Subscribers(ctx) {
			if time.Now().After(deadline) {
				t.Fatal("never subscribed")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	subscribed()
	tab := h.Subscribe(1, "s1")
	// The subscription's connection drops (Valkey restarted, a network blip).
	if err := c.Do(ctx, c.B().Arbitrary("CLIENT", "KILL").Args("TYPE", "pubsub").Build()).Error(); err != nil {
		t.Fatal(err)
	}
	select {
	case _, open := <-tab.C:
		if open {
			t.Fatal("an event came instead of the end")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the stream open across the loss never ended")
	}
	// A stream opened after hears events again.
	subscribed()
	again := h.Subscribe(1, "s1")
	defer h.Unsubscribe(again)
	if err := h.Publish(ctx, []int64{1}, nil, Notification, map[string]int{"id": 6}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-again.C:
		if ev.Type != Notification {
			t.Fatalf("got %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no event after the subscription came back")
	}
}

// The mark another instance sends for its own loss ends nothing here.
func TestAnotherInstancesMarkEndsNothing(t *testing.T) {
	h := NewHub(nil, slog.Default())
	s := h.Subscribe(1, "x")
	defer h.Unsubscribe(s)
	h.deliver(`{"type":"_resync","data":"not-ours"}`)
	h.deliver(`{"u":[1],"type":"ping"}`)
	select {
	case ev, open := <-s.C:
		if !open || ev.Type != Ping {
			t.Fatalf("got %+v open=%v", ev, open)
		}
	case <-time.After(time.Second):
		t.Fatal("the stream heard nothing")
	}
}

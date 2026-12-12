// Command sipcall is the phone caller in the dial-in proof
// (internal/httpapi talk_dialin_chain_test.go; scripts/test-dialin.sh).
// It is built inside LiveKit's SIP repository at the tag Hearth deploys
// (Dockerfile beside it), to use that repository's own test caller
// (pkg/siptest) and test participant (test/lktest), which send and find
// tones in audio.
//
// It dials the number at LiveKit's SIP service, keys a wrong PIN and then
// the right one, and joins the meeting's call itself as a listener
// ("probe"). Then it proves the audio both ways: a tone the phone sends
// is heard in the call (it goes through Hearth's dial-in agent once the
// caller is let in), and a tone sent in the call is heard on the phone.
// It stays on the line a little (-hold), hangs up, and exits 0 when both
// are heard, 1 otherwise.
package main

import (
	"context"
	"flag"
	"net/netip"
	"time"

	"github.com/livekit/sip/pkg/siptest"
	"github.com/livekit/sip/test/lktest"
)

func main() {
	sipAddr := flag.String("sip", "", "LiveKit's SIP service, host:port")
	to := flag.String("to", "", "the number dialled")
	from := flag.String("from", "", "the caller's number")
	wrong := flag.String("wrong", "", "a wrong PIN keyed first")
	pin := flag.String("pin", "", "the meeting's PIN")
	lkURL := flag.String("lk", "", "LiveKit's ws:// address")
	key := flag.String("key", "", "LiveKit's API key")
	secret := flag.String("secret", "", "LiveKit's API secret")
	room := flag.String("room", "", "the meeting call's LiveKit room")
	wait := flag.Duration("wait", 3*time.Minute, "how long to wait for each tone")
	hold := flag.Duration("hold", 10*time.Second, "how long to stay on the line after both tones")
	flag.Parse()

	lktest.TestMain(func(ctx context.Context, t lktest.TB) {
		phone, err := siptest.NewClient("phone", siptest.ClientConfig{IP: netip.MustParseAddr("127.0.0.1"), Number: *from,
			OnMediaTimeout: func() { t.Log("phone: no audio for a while") }})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(phone.Close)
		if err := phone.Dial(*sipAddr, "hearth.test", *to, nil); err != nil {
			t.Fatal("dial: ", err)
		}
		t.Log("phone: answered")
		// The agent joins the waiting room within a second or two, then
		// asks for the PIN; keys pressed during its prompt count.
		time.Sleep(4 * time.Second)
		if err := phone.SendDTMF(*wrong + "#"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Second)
		if err := phone.SendDTMF(*pin + "#"); err != nil {
			t.Fatal(err)
		}
		t.Log("phone: PIN keyed")

		probe := lktest.New(*lkURL, *key, *secret).ConnectParticipant(t, *room, "probe", nil)
		// The phone's tone, heard in the call once the caller is let in.
		// A tone's number n is 2^n periods in a 20 ms frame: 3 is 400 Hz
		// and 4 is 800 Hz, both well inside a phone line's 4 kHz (7 was
		// above it and came through folded to another tone).
		sctx, stop := context.WithCancel(ctx)
		go func() { _ = phone.SendSignal(sctx, -1, 3) }()
		wctx, cancel := context.WithTimeout(ctx, *wait)
		if err := probe.WaitSignals(wctx, []int{3}, nil); err != nil {
			t.Fatal("the phone was not heard in the call: ", err)
		}
		cancel()
		stop()
		t.Log("call: heard the phone")
		// The call's tone, heard on the phone.
		sctx, stop = context.WithCancel(ctx)
		go func() { _ = probe.SendSignal(sctx, -1, 4) }()
		wctx, cancel = context.WithTimeout(ctx, *wait)
		if err := phone.WaitSignals(wctx, []int{4}, nil); err != nil {
			t.Fatal("the call was not heard on the phone: ", err)
		}
		cancel()
		stop()
		t.Log("phone: heard the call")
		// On the line a while, so the test sees the caller in the call
		// before they hang up.
		time.Sleep(*hold)
	})
}

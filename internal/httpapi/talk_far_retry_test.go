package httpapi_test

import "testing"

// TestTriedAgainSoon: what another server did not take is sent again within
// seconds, without waiting for the sweep.
func TestTriedAgainSoon(t *testing.T) {
	here, there, _ := twoServers(t, talkOn)
	dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
	at := startFar(t, dan.client, "ana@"+there.base)
	in := acceptFar(t, ana.client, "dan@"+here.base)
	soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, at))["state"] == nil })
	start := there.stop(t)
	dan.say(t, at, "While you were out")
	soon(t, "it was tried", func() bool {
		var tries int
		if err := here.app.Pool.QueryRow(t.Context(), "SELECT tries FROM talk_followers WHERE room_id = $1", at).Scan(&tries); err != nil {
			t.Fatal(err)
		}
		return tries == 1
	})
	start()
	same(t, here, at, there, in)
}

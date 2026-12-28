package httpapi_test

import (
	"fmt"
	"testing"

	"hearth/internal/publink"
)

// TestTooManyOffers: another server takes only so many shares, chats and
// groups for one person at a time, and who offers one more reads that.
func TestTooManyOffers(t *testing.T) {
	here, there, _ := twoServers(t, talkOn)
	dan, wanda := newTalker(t, here, "dan"), newTalker(t, there, "wanda")
	address := "wanda@" + there.base
	first := startFar(t, dan.client, address)
	acceptFar(t, wanda.client, "dan@"+here.base)
	soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, first))["state"] == nil })
	number := peerIn(t, dan, first)
	share := func(n int) resp {
		path := fmt.Sprintf("/Folder %d", n)
		must(t, dan.do("POST", "/api/v1/files/folder", map[string]string{"path": path}), 201)
		return dan.do("POST", "/api/v1/shares", map[string]any{"path": path, "type": "remote", "with": address, "permissions": 1})
	}
	// The chat was the first.
	for n := 1; n < publink.Limit; n++ {
		must(t, share(n), 201)
	}
	refused := func(what string, r resp) {
		t.Helper()
		if r.status != 429 || r.code() != "remote_too_many" {
			t.Errorf("%s: %d %s", what, r.status, r.raw)
		}
	}
	refused("one more share", share(publink.Limit))
	at := createStandard(t, dan, "group", "Garden")
	refused("a group", dan.do("POST", roomPath(at, "/members"), map[string]any{"joiners": []map[string]any{{"user": number}}}))
	if got := inGroup(t, dan, at); got != "dan owner" {
		t.Errorf("in the group: %s", got)
	}
}

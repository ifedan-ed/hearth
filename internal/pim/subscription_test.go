package pim_test

import (
	"strings"
	"testing"

	"hearth/internal/pim"
)

// Where a subscription comes from is its owner's alone: someone it is
// shared with sees that it is one, and can still name and hide it.
func TestSubscriptionAddressIsTheOwners(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	const secret = "https://feeds.example/private-key/h.ics"
	sub, err := e.p.CreateCollection(e.ctx, ada, pim.NewCollection{Kind: pim.KindSubscription, Name: "Rota", SourceURL: secret})
	if err != nil || sub.SourceURL != secret {
		t.Fatalf("%+v %v", sub, err)
	}
	if err := e.p.SetRefreshResult(e.ctx, sub.ID, `Get "`+secret+`": no such host`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.p.ShareWith(e.ctx, ada, sub.ID, "user", bob.ID, false); err != nil {
		t.Fatal(err)
	}
	all, err := e.p.Collections(e.ctx, bob, pim.KindSubscription)
	if err != nil || len(all) != 1 {
		t.Fatalf("bob sees %+v %v", all, err)
	}
	one, err := e.p.Collection(e.ctx, bob, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := e.p.UpdateCollection(e.ctx, bob, sub.ID, pim.NewCollection{Name: "Ada's rota", Color: one.Color, Refresh: one.Refresh}, true)
	if err != nil || renamed.Name != "Ada's rota" || !renamed.Hidden {
		t.Fatalf("renamed: %+v %v", renamed, err)
	}
	for _, c := range []pim.Collection{all[0], one, renamed} {
		if c.Kind != pim.KindSubscription || c.SourceURL != "" || c.RefreshErr == "" || strings.Contains(c.RefreshErr, "private-key") {
			t.Errorf("bob is told %+v", c)
		}
	}
	if own, err := e.p.Collection(e.ctx, ada, sub.ID); err != nil || own.SourceURL != secret || own.Name != "Rota" || !strings.Contains(own.RefreshErr, "no such host") {
		t.Errorf("the owner is told %+v %v", own, err)
	}
}

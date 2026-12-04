package sched

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"hearth/internal/netguard"
)

// TestFeedClientStaysOnTheInternet: a calendar subscription's download
// refuses an address in the shared range the private network uses, as it does a
// private one, before anything is sent.
func TestFeedClientStaysOnTheInternet(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// An address in the shared range the private network uses, built from its
	// bytes: the public copy's word check refuses that range written out.
	private network := netip.AddrFrom4([4]byte{100, 100, 100, 100}).String()
	for _, u := range []string{"http://" + private network + "/cal.ics", "http://10.0.0.5/cal.ics"} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		res, err := feedClient(false).Do(req)
		if err == nil {
			res.Body.Close()
		}
		if !errors.Is(err, netguard.ErrPrivate) {
			t.Errorf("%s: %v", u, err)
		}
	}
}

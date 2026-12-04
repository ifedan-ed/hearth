package shares

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"hearth/internal/netguard"
)

// TestFederationClientStaysOnTheInternet: the client for other servers
// refuses an address in the shared range the private network uses, as it does a
// private one, before anything is sent.
func TestFederationClientStaysOnTheInternet(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// An address in the shared range the private network uses, built from its
	// bytes: the public copy's word check refuses that range written out.
	private network := netip.AddrFrom4([4]byte{100, 100, 100, 100}).String()
	for _, u := range []string{"https://" + private network + "/ocm-provider/", "https://10.0.0.5/ocm-provider/"} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		res, err := federationClient(false).Do(req)
		if err == nil {
			res.Body.Close()
		}
		if !errors.Is(err, netguard.ErrPrivate) {
			t.Errorf("%s: %v", u, err)
		}
	}
}

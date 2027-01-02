package auth

import (
	"context"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/auth/tries"
	"hearth/internal/fault"
	"hearth/internal/publink"
)

// What a signed-out stranger may begin: an app's sign-in on the web page
// (appsignin.go), a passkey sign-in's prompt (passkeys.go), a device's
// connection (syncgrant.go) and a sync app's login flow (internal/ocs). Each keeps a record until it is answered or
// its minutes are over, so without a bound a script fills Valkey.
//
// The bound is on how many begin in a minute, never on how many are open:
// at most the records' life times the rate can then be kept, nothing that
// waits is ever pushed out for something newer, and the ones people walked
// away from hold nobody back. One network's share (an IPv4 address, an IPv6
// /64) is well above what an office or a phone company's shared address
// begins; past it, that network waits for the minute to end. The overall
// share bounds a flood from many networks.
const startWindow = time.Minute

// startGate is the two counts of one kind of record.
type startGate struct {
	perNetwork, overall *publink.Limiter
}

func newStartGate(kv valkey.Client, name string, perNetwork, overall int64) *startGate {
	return &startGate{perNetwork: publink.NewLimiterOf(kv, name+"-net", perNetwork, startWindow),
		overall: publink.NewLimiterOf(kv, name+"-all", overall, startWindow)}
}

// begin counts one record begun from c's network, refusing past either
// share. A network past its own is refused before it uses up everybody's.
// Without Valkey nothing begins, as nothing could be kept.
func (g *startGate) begin(ctx context.Context, c Client) error {
	for _, l := range []struct {
		of  *publink.Limiter
		key string
	}{{g.perNetwork, tries.Network(c.IP)}, {g.overall, "all"}} {
		ok, err := l.of.Allow(ctx, l.key)
		if err != nil {
			return tries.ErrUnavailable
		}
		if !ok {
			return fault.TooMany(startWindow)
		}
	}
	return nil
}

// How many login flows may begin in a minute: at some six hundred bytes
// each, kept twenty minutes, about 12 MB of Valkey at the very most.
const (
	flowStartsPerNetwork = 60
	flowStartsOverall    = 1000
)

// BeginLoginFlow counts a login flow begun by c (internal/ocs, which keeps
// it), refusing past the bounds.
func (s *Service) BeginLoginFlow(ctx context.Context, c Client) error {
	return s.flowStarts.begin(ctx, c)
}

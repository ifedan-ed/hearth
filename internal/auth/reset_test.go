package auth

import (
	"errors"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
	"time"

	"hearth/internal/auth/password"
	"hearth/internal/auth/tries"
	"hearth/internal/testenv"
)

// TestUnknownResetLinkIsNotHashed: a reset link nobody was sent is refused
// before its password is hashed, so a stream of them takes none of the
// places sign-ins wait for. The hasher here has no place at all: a hash
// would wait for ever.
func TestUnknownResetLinkIsNotHashed(t *testing.T) {
	pool, kv := testenv.Postgres(t), testenv.Valkey(t)
	s := &Service{pool: pool, kv: kv, hasher: &password.Hasher{}, tries: tries.New(kv, 30, time.Minute), log: slog.Default()}
	got := make(chan error, 1)
	go func() {
		_, err := s.ResetFinish(t.Context(), Client{IP: netip.MustParseAddr("192.0.2.1")}, strings.Repeat("A", 43), "a new long password")
		got <- err
	}()
	select {
	case err := <-got:
		if !errors.Is(err, errResetGone) {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the password of an unknown link is hashed")
	}
}

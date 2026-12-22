package auth

import (
	"testing"

	"github.com/go-webauthn/webauthn/protocol"

	"hearth/internal/auth/password"
	"hearth/internal/nativeapp"
)

// The relying party accepts a passkey's client data from the web's own
// origin (browsers, and the Apple apps through webcredentials) and from
// the Android apps' signing keys (Credential Manager's origins), and from
// nothing else: another app's key, another site.
func TestPasskeyOriginsIncludeTheAndroidApp(t *testing.T) {
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	s, err := New(Deps{Hasher: password.NewHasher(fast, 1, ""), Origin: "https://hearth.example.com", RPID: "hearth.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := s.webauthn.Config
	verify := func(origin string) error {
		cd := protocol.CollectedClientData{Type: protocol.AssertCeremony, Challenge: "c2FtZQ", Origin: origin}
		return cd.Verify("c2FtZQ", protocol.AssertCeremony, cfg.RPOrigins, cfg.RPOpaqueOrigins, cfg.RPTopOrigins, cfg.RPTopOriginVerificationMode, false)
	}
	for _, ok := range []string{"https://hearth.example.com", nativeapp.AndroidOrigins()[0]} {
		if err := verify(ok); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"https://evil.example", "android:apk-key-hash:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "ios:bundle-id:com.maintainer.hearth"} {
		if err := verify(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

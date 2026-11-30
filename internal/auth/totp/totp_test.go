package totp

import (
	"strings"
	"testing"
	"time"
)

// RFC 6238 appendix B's SHA-1 vectors (its 8-digit codes, last 6 digits).
func TestRFCVectors(t *testing.T) {
	secret := []byte("12345678901234567890")
	for unix, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130"} {
		if got := Code(secret, unix/30); got != want {
			t.Errorf("t=%d: got %s want %s", unix, got, want)
		}
	}
}

func TestCheckWindow(t *testing.T) {
	secret, _ := NewSecret()
	now := time.Unix(1700000000, 0)
	cur := Step(now)
	for _, d := range []int64{-1, 0, 1} {
		code := Code(secret, cur+d)
		if step, ok := Check(secret, code[:3]+" "+code[3:], now); !ok || step != cur+d {
			t.Errorf("offset %d refused", d)
		}
	}
	for _, d := range []int64{-3, 3} {
		if _, ok := Check(secret, Code(secret, cur+d), now); ok {
			t.Errorf("offset %d accepted", d)
		}
	}
	if _, ok := Check(secret, "12345", now); ok {
		t.Error("short code accepted")
	}
}

func TestURI(t *testing.T) {
	u := URI([]byte("12345678901234567890"), "Hearth", "dan vics")
	if !strings.HasPrefix(u, "otpauth://totp/Hearth:dan%20vics?") || !strings.Contains(u, "secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ") {
		t.Fatal(u)
	}
}

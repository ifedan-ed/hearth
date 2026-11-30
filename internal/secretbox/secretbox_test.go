package secretbox

import (
	"bytes"
	"errors"
	"testing"
)

func TestSealOpen(t *testing.T) {
	b, err := New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s, err := b.Seal([]byte("secret"), "totp:1")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b.Open(s, "totp:1"); err != nil || string(got) != "secret" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := b.Open(s, "totp:2"); !errors.Is(err, ErrOpen) {
		t.Fatal("opened under another context")
	}
	other, _ := New(bytes.Repeat([]byte{8}, 32))
	if _, err := other.Open(s, "totp:1"); !errors.Is(err, ErrOpen) {
		t.Fatal("opened with another key")
	}
	s[len(s)-1] ^= 1
	if _, err := b.Open(s, "totp:1"); !errors.Is(err, ErrOpen) {
		t.Fatal("opened a damaged value")
	}
	if _, err := b.Open([]byte{1, 2}, "x"); !errors.Is(err, ErrOpen) {
		t.Fatal("opened a short value")
	}
	if _, err := New([]byte("short")); err == nil {
		t.Fatal("short key accepted")
	}
}

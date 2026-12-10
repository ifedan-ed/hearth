package mailprov

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestOutcomeOf: only an Argon2id answer without an end is imported;
// every other answer is a reason from a fixed list, whatever the server
// sends.
func TestOutcomeOf(t *testing.T) {
	for _, c := range []struct {
		in   AccountPassword
		want ImportOutcome
	}{
		{AccountPassword{Format: "argon2id", Hash: "$argon2id$..."}, ImportOutcome{Imported: true}},
		{AccountPassword{Format: "argon2id", Hash: "$argon2id$...", ExpiresAt: "2027-01-01T00:00:00Z"}, ImportOutcome{Why: "expiry"}},
		{AccountPassword{Format: "none"}, ImportOutcome{Why: "none"}},
		{AccountPassword{Format: "unsupported", Reason: "format"}, ImportOutcome{Why: "format"}},
		{AccountPassword{Format: "unsupported", Reason: "second_factor"}, ImportOutcome{Why: "second_factor"}},
		{AccountPassword{Format: "unsupported", Reason: "several"}, ImportOutcome{Why: "several"}},
		{AccountPassword{Format: "unsupported", Reason: "<b>anything</b>"}, ImportOutcome{Why: "unsupported"}},
		{AccountPassword{Format: "bcrypt", Hash: "$2y$..."}, ImportOutcome{Why: "unsupported"}},
		{AccountPassword{}, ImportOutcome{Why: "unsupported"}},
	} {
		if got := outcomeOf(c.in); got != c.want {
			t.Errorf("%v: %+v, want %+v", c.in, got, c.want)
		}
	}
}

// TestAccountPasswordAnswers: the export call as Hearth Mail answers it
// (POST /api/hearth/account-password with the provisioning key), each
// status to its error, and the hash never in an error or in %v.
func TestAccountPasswordAnswers(t *testing.T) {
	const hash = "$argon2id$v=19$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0$a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5"
	status := http.StatusOK
	var gotBody, gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody, gotAuth, gotPath = string(b), r.Header.Get("Authorization"), r.Method+" "+r.URL.Path
		w.WriteHeader(status)
		if status == http.StatusOK {
			fmt.Fprintf(w, `{"account":"ada@example.org","format":"argon2id","hash":%q}`, hash)
		} else {
			// An error answer that quotes a hash must not reach an error.
			fmt.Fprintf(w, `{"error":"x","echo":%q}`, hash)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL+"/", "the-key", nil)
	ctx := context.Background()

	pw, err := c.AccountPassword(ctx, "ada@example.org", "hearth:abc:7")
	if err != nil || pw.Format != "argon2id" || pw.Hash != hash {
		t.Fatalf("200: %v %v", pw, err)
	}
	if gotPath != "POST /api/hearth/account-password" || gotAuth != "Bearer the-key" || gotBody != `{"account":"ada@example.org","externalId":"hearth:abc:7"}` {
		t.Fatalf("the request: %s, %q, %s", gotPath, gotAuth, gotBody)
	}
	if s := fmt.Sprintf("%v %+v %s", pw, pw, pw); strings.Contains(s, "argon2id$") {
		t.Fatalf("an AccountPassword printed its hash: %s", s)
	}
	for code, want := range map[int]error{http.StatusForbidden: ErrRefused, http.StatusNotFound: ErrNoExport, http.StatusBadGateway: ErrUnavailable, http.StatusUnauthorized: nil} {
		status = code
		_, err := c.AccountPassword(ctx, "ada@example.org", "hearth:abc:7")
		if err == nil || (want != nil && !errors.Is(err, want)) {
			t.Fatalf("HTTP %d: %v, want %v", code, err, want)
		}
		if strings.Contains(err.Error(), "argon2") {
			t.Fatalf("HTTP %d: the error quotes the body: %v", code, err)
		}
	}
	srv.Close()
	if _, err := c.AccountPassword(ctx, "ada@example.org", "hearth:abc:7"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("server away: %v", err)
	}
}

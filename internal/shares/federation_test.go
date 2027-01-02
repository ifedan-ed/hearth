package shares_test

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/ocm"
	"hearth/internal/publink"
	"hearth/internal/shares"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// olderServer is another server that does not sign its requests; its
// address.
func olderServer(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"enabled": true, "apiVersion": "1.0-proposal1", "endPoint": "http://localhost/ocm"}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// offer is a share the server from offers to someone at hearth.test.
func offer(from, to, id, secret string) shares.IncomingShare {
	in := shares.IncomingShare{ShareWith: to + "@hearth.test", Name: "Report.pdf", ProviderID: shares.FlexString(id), Owner: "ann@" + from,
		OwnerDisplayName: "Ann", ShareType: "user", ResourceType: "file"}
	in.Protocol.Name = "webdav"
	in.Protocol.Options = &shares.OCMOptions{SharedSecret: secret}
	return in
}

// notices counts a person's notifications.
func (e *env) notices(userID int64) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, "SELECT count(*) FROM notifications WHERE user_id = $1", userID).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// TestFederatedOfferNeverReplaced: whoever posts an offer is not signed
// in, so a second post naming a share that is already there (same
// server, share id and recipient) changes nothing of it, its secret and
// name least of all, and tells the recipient nothing again. Before, the
// second post replaced the secret of a share already accepted.
func TestFederatedOfferNeverReplaced(t *testing.T) {
	e := newEnv(t, false)
	older := olderServer(t)
	dan := e.user("dan", "user")
	if _, err := e.sh.Receive(e.ctx, ocm.Request{}, offer(older, "dan", "12", "the owner's secret")); err != nil {
		t.Fatal(err)
	}
	before, err := e.q.RemoteSharesOfUser(e.ctx, dan.ID)
	if err != nil || len(before) != 1 {
		t.Fatalf("the offer: %+v %v", before, err)
	}
	again := offer(older, "dan", "12", "somebody else's secret")
	again.Name = "Other.pdf"
	name, err := e.sh.Receive(e.ctx, ocm.Request{}, again)
	if err != nil || name != "dan" {
		t.Fatalf("the second post is answered like the first: %q %v", name, err)
	}
	after, _ := e.q.RemoteSharesOfUser(e.ctx, dan.ID)
	if len(after) != 1 || !bytes.Equal(after[0].SecretEnc, before[0].SecretEnc) || after[0].Name != "Report.pdf" {
		t.Fatalf("the second post changed the share: %+v", after)
	}
	if n := e.notices(dan.ID); n != 1 {
		t.Fatalf("%d notices for one share", n)
	}
}

// TestFederatedOfferTellsNothing: the route answers an offer for nobody
// exactly as one that was kept (the name as sent, never a display name),
// finds recipients by username only (not by e-mail address), and stores
// and announces nothing for those it does not take: an unknown name, an
// address, a guest.
func TestFederatedOfferTellsNothing(t *testing.T) {
	e := newEnv(t, false)
	older := olderServer(t)
	if _, err := e.us.Create(e.ctx, audit.Actor{}, users.NewUser{Username: "dan", DisplayName: "Maintainer Example", Email: "dan@mail.example",
		Password: "long enough password", Kind: "user"}); err != nil {
		t.Fatal(err)
	}
	e.user("gus", "guest")
	for _, to := range []string{"dan", "nobody", "dan@mail.example", "gus"} {
		name, err := e.sh.Receive(e.ctx, ocm.Request{}, offer(older, to, "5", "s3cr3t"))
		if err != nil || name != to {
			t.Errorf("%s: answered %q %v, want the name as sent", to, name, err)
		}
	}
	// Nor does text the database would refuse, for a real account only.
	for _, spoil := range []func(in *shares.IncomingShare){
		func(in *shares.IncomingShare) { in.SenderDisplayName = "Ann\x00" },
		func(in *shares.IncomingShare) { in.Name = "Report\x00.pdf" },
		func(in *shares.IncomingShare) { in.ProviderID = "6\x00" },
		func(in *shares.IncomingShare) { in.ProviderID = shares.FlexString(strings.Repeat("6", 1001)) },
	} {
		for _, to := range []string{"dan", "nobody"} {
			in := offer(older, to, "6", "s3cr3t")
			spoil(&in)
			var f *fault.Error
			if _, err := e.sh.Receive(e.ctx, ocm.Request{}, in); !errors.As(err, &f) || f.Status != 400 {
				t.Errorf("%s: %v, want a refusal", to, err)
			}
		}
	}
	var rows int
	if err := e.pool.QueryRow(e.ctx, "SELECT count(*) FROM remote_shares").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d offers kept, want dan's alone (%v)", rows, err)
	}
}

// TestFederatedOffersLimited: the one control on the route is the public
// pages' limiter, per recipient name: past it every offer for that name
// is refused alike (429), a name that is no account included, while
// another name's offers go on.
func TestFederatedOffersLimited(t *testing.T) {
	e := newEnv(t, false)
	older := olderServer(t)
	limited := shares.New(shares.Deps{Pool: e.pool, Log: slog.Default(), Origin: "https://hearth.test",
		Federation: shares.Federation{OCM: ocm.New(ocm.Config{Log: slog.Default(), Origin: "https://hearth.test", Enabled: true, AllowInsecure: true}),
			Offers: publink.NewLimiter(testenv.Valkey(t), "ocmtest")}})
	for i := 0; i < publink.Limit; i++ {
		if _, err := limited.Receive(e.ctx, ocm.Request{}, offer(older, "nobody", "1", "s")); err != nil {
			t.Fatalf("offer %d: %v", i+1, err)
		}
	}
	var f *fault.Error
	if _, err := limited.Receive(e.ctx, ocm.Request{}, offer(older, "Nobody", "1", "s")); !errors.As(err, &f) || f.Status != 429 {
		t.Fatalf("past the limit: %v", err)
	}
	if _, err := limited.Receive(e.ctx, ocm.Request{}, offer(older, "somebody", "1", "s")); err != nil {
		t.Fatalf("another name: %v", err)
	}
}

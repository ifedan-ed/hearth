package shares_test

import (
	"bytes"
	"errors"
	"log/slog"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/publink"
	"hearth/internal/shares"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// offer is a share another server offers to someone at hearth.test.
func offer(to, id, secret string) shares.IncomingShare {
	in := shares.IncomingShare{ShareWith: to + "@hearth.test", Name: "Report.pdf", ProviderID: shares.FlexString(id), Owner: "ann@cloud.example.org",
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
	dan := e.user("dan", "user")
	if _, err := e.sh.Receive(e.ctx, offer("dan", "12", "the owner's secret")); err != nil {
		t.Fatal(err)
	}
	before, err := e.q.RemoteSharesOfUser(e.ctx, dan.ID)
	if err != nil || len(before) != 1 {
		t.Fatalf("the offer: %+v %v", before, err)
	}
	again := offer("dan", "12", "somebody else's secret")
	again.Name = "Other.pdf"
	name, err := e.sh.Receive(e.ctx, again)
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
	if _, err := e.us.Create(e.ctx, audit.Actor{}, users.NewUser{Username: "dan", DisplayName: "Maintainer Example", Email: "dan@mail.example",
		Password: "long enough password", Kind: "user"}); err != nil {
		t.Fatal(err)
	}
	e.user("gus", "guest")
	for _, to := range []string{"dan", "nobody", "dan@mail.example", "gus"} {
		name, err := e.sh.Receive(e.ctx, offer(to, "5", "s3cr3t"))
		if err != nil || name != to {
			t.Errorf("%s: answered %q %v, want the name as sent", to, name, err)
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
	limited := shares.New(shares.Deps{Pool: e.pool, Log: slog.Default(), Origin: "https://hearth.test",
		Federation: shares.Federation{Enabled: true, Offers: publink.NewLimiter(testenv.Valkey(t), "ocmtest")}})
	for i := 0; i < publink.Limit; i++ {
		if _, err := limited.Receive(e.ctx, offer("nobody", "1", "s")); err != nil {
			t.Fatalf("offer %d: %v", i+1, err)
		}
	}
	var f *fault.Error
	if _, err := limited.Receive(e.ctx, offer("Nobody", "1", "s")); !errors.As(err, &f) || f.Status != 429 {
		t.Fatalf("past the limit: %v", err)
	}
	if _, err := limited.Receive(e.ctx, offer("somebody", "1", "s")); err != nil {
		t.Fatalf("another name: %v", err)
	}
}

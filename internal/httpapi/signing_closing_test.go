package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/files"
	"hearth/internal/signing"
)

// The work after a request's last signature (internal/signing finish.go),
// when something comes between.

// twoSigners sends doc to two outside signers at once (Ann and Ben) and
// returns the request's id and their links' tokens.
func twoSigners(t *testing.T, oc *client, doc files.Node, more map[string]any) (int64, []string) {
	t.Helper()
	body := map[string]any{"fileId": doc.ID, "ordered": false,
		"signers": []any{map[string]any{"name": "Ann", "email": "ann@example.org", "verify": "link"}, map[string]any{"name": "Ben", "email": "ben@example.org", "verify": "link"}},
		"fields": []any{
			map[string]any{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 60, "y": 600, "w": 180, "h": 50}},
			map[string]any{"signer": 1, "kind": "signature", "box": map[string]any{"page": 1, "x": 320, "y": 600, "w": 180, "h": 50}},
		}}
	for k, v := range more {
		body[k] = v
	}
	r := must(t, oc.do("POST", "/api/v1/signing/requests", body), 200)
	var toks []string
	for _, s := range r.body["signers"].([]any) {
		l := s.(map[string]any)["link"].(string)
		toks = append(toks, l[strings.LastIndex(l, "/")+1:])
	}
	return int64(r.body["id"].(float64)), toks
}

// consentAndSign signs with a link, as its page does.
func consentAndSign(t *testing.T, c *client, token string) resp {
	t.Helper()
	must(t, c.do("POST", "/api/v1/sign/"+token+"/consent", nil), 200)
	return must(t, c.do("POST", "/api/v1/sign/"+token+"/sign", map[string]any{"source": "drawn", "signature": signaturePNG()}), 200)
}

// The last signer's page goes away as soon as their signature is kept:
// the request is completed all the same.
func TestSigningFinishesWhenThePageCloses(t *testing.T) {
	e, _, mb := signingEnv(t)
	owner := e.user("olga", false, "user")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	doc := e.textPDF(files.User{ID: owner.ID, Username: "olga"}, "/Lease.pdf", "Lease")
	id, tk := oneSigner(t, oc, doc, "Lee", "lee@example.org", "link")
	must(t, anon.do("POST", "/api/v1/sign/"+tk+"/consent", nil), 200)

	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	go func() {
		for ctx.Err() == nil {
			var status string
			_ = e.app.Pool.QueryRow(context.Background(), "SELECT status FROM sign_signers WHERE request_id = $1", id).Scan(&status)
			if status == "signed" {
				leave()
			}
			time.Sleep(time.Millisecond)
		}
	}()
	ls, err := e.app.Signing.SignerByLink(ctx, tk, signing.Visitor{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Signing.SignAsSigner(ctx, ls, signing.SignerInput{Signature: signaturePNG(), Source: "drawn"}, signing.Client{}); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil {
		t.Fatal("the page was never closed")
	}
	r := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	if r.body["status"] != "completed" || r.body["resultPath"] != "/Lease (signed).pdf" || r.body["record"] != true {
		t.Fatalf("after the page closed: %s", r.raw)
	}
	mb.to(t, "lee@example.org", "Completed")
}

// A request everyone has signed whose closing work nobody knows of any
// more (the server stopped in between, no job waits): the hourly sweep
// finishes it, also when its end date has passed since.
func TestSigningSweepFinishes(t *testing.T) {
	e, _, mb := signingEnv(t)
	owner := e.user("olga", false, "user")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	doc := e.textPDF(files.User{ID: owner.ID, Username: "olga"}, "/Lease.pdf", "Lease")
	id, toks := twoSigners(t, oc, doc, nil)
	consentAndSign(t, anon, toks[0])
	// Ben sees that Ann signed, not how she proved who she is.
	if v := must(t, anon.do("GET", "/api/v1/sign/"+toks[1], nil), 200); v.body["others"].([]any)[0].(map[string]any)["status"] != "signed" ||
		v.body["others"].([]any)[0].(map[string]any)["verified"] != nil {
		t.Errorf("Ben's view of Ann: %s", v.raw)
	}
	// As the stop leaves it: the second signed, the request still open.
	if _, err := e.app.Pool.Exec(t.Context(), "UPDATE sign_signers SET status = 'signed', signed_at = now() WHERE request_id = $1", id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(t.Context(), "UPDATE sign_requests SET expires_at = now() - interval '1 minute' WHERE id = $1", id); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Signing.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	r := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	if r.body["status"] != "completed" || r.body["resultPath"] != "/Lease (signed).pdf" || r.body["record"] != true {
		t.Fatalf("after the sweep: %s", r.raw)
	}
	mb.to(t, "ben@example.org", "Completed")

	// Stopped after the record was sealed, before the time to renew its
	// archive timestamp was kept: that is made good too.
	if _, err := e.app.Pool.Exec(t.Context(), "UPDATE sign_requests SET archive = false, archive_due = NULL, certificate_path = '' WHERE id = $1", id); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Signing.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	r = must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	if r.body["archive"] != true || r.body["archiveDue"] == nil {
		t.Fatalf("the archive timestamp is not renewed: %s", r.raw)
	}
}

// The sender's files have no room for their copies: the signers get
// theirs all the same, and once. With room again the sender gets both,
// under a name files can have whatever the request is called.
func TestSigningCopiesWhenTheSenderHasNoRoom(t *testing.T) {
	e, _, mb := signingEnv(t)
	owner, bob := e.user("olga", false, "user"), e.user("bob", false, "user")
	oc, bc, anon := e.client(), e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	must(t, bc.signin("bob", pw), 200)
	fu, bu := files.User{ID: owner.ID, Username: "olga"}, files.User{ID: bob.ID, Username: "bob"}
	doc := e.textPDF(fu, "/Lease.pdf", "Lease")
	id, toks := twoSigners(t, oc, doc, map[string]any{"name": "Lease 2026/27 " + strings.Repeat("ж", 90),
		"signers": []any{map[string]any{"username": "bob", "verify": "link"}, map[string]any{"name": "Carol", "email": "carol@example.org", "verify": "link"}}})
	room := func(bytes int64) {
		t.Helper()
		if err := e.app.Files.SetUserQuota(t.Context(), audit.Actor{Name: "test"}, owner.ID, bytes); err != nil {
			t.Fatal(err)
		}
	}
	room(1)
	consentAndSign(t, anon, toks[0])
	consentAndSign(t, anon, toks[1])
	get := func() resp {
		return must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	}
	if r := get(); r.body["status"] != "completed" || r.body["resultPath"] != nil {
		t.Fatalf("with no room: %s", r.raw)
	}
	mb.to(t, "carol@example.org", "Completed")
	waitUntil(t, func() bool { return has(kindsOf(get()), "copy_sent") }, "the trail's note of Carol's mail")

	room(-1)
	waitUntil(t, func() bool {
		if err := e.app.Signing.Sweep(t.Context()); err != nil {
			t.Fatal(err)
		}
		return get().body["certificatePath"] != nil
	}, "the sender's copies")
	r := get()
	for key, suffix := range map[string]string{"resultPath": " (signed).pdf", "certificatePath": " (signing certificate).pdf"} {
		p, _ := r.body[key].(string)
		if !strings.HasPrefix(p, "/Lease 2026-27 ж") || !strings.HasSuffix(p, suffix) {
			t.Errorf("%s: %q", key, p)
			continue
		}
		e.readFile(fu, p)
		// Bob's, at the top of his files.
		e.readFile(bu, p)
	}
	l := must(t, bc.do("GET", "/api/v1/files/list?path=/", nil), 200)
	if n := strings.Count(string(l.raw), `"name":"Lease`); n != 2 {
		t.Errorf("bob has %d copies, want the document and its certificate: %s", n, l.raw)
	}
	mails := 0
	mb.mu.Lock()
	for _, m := range mb.msgs {
		if m.To == "carol@example.org" && strings.Contains(m.Subject, "Completed") {
			mails++
		}
	}
	mb.mu.Unlock()
	if mails != 1 {
		t.Errorf("Carol was mailed %d times", mails)
	}
}

// A request cancelled while the work after its last signature runs stays
// cancelled: the work does not write over it.
func TestSigningCancelledWhileFinishing(t *testing.T) {
	e, pki, _ := signingEnv(t)
	owner := e.user("olga", false, "user")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	doc := e.textPDF(files.User{ID: owner.ID, Username: "olga"}, "/Lease.pdf", "Lease")
	id, tk := oneSigner(t, oc, doc, "Lee", "lee@example.org", "link")
	// The evidence is asked for as the work begins, before it writes.
	var cancelled resp
	var once sync.Once
	e.app.Signing.SetEvidence(func() [][]byte {
		once.Do(func() { cancelled = oc.do("POST", fmt.Sprintf("/api/v1/signing/requests/%d/cancel", id), nil) })
		return [][]byte{pki.CRL(t)}
	})
	consentAndSign(t, anon, tk)
	must(t, cancelled, 200)
	r := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	if r.body["status"] != "cancelled" || r.body["resultPath"] != nil || has(kindsOf(r), "completed") {
		t.Fatalf("cancelled while it was being finished: %s", r.raw)
	}
}

// Many press Sign at the same moment, on a server with few database
// connections: the one link many times, then the last signature of more
// requests than there are connections. Nobody waits for a connection that
// another of them holds: each link signs once, and every request is
// completed.
func TestSigningManyAtOnce(t *testing.T) {
	const conns = 8
	e, _, _ := signingEnv(t, func(c *config.Config) { c.DatabaseMaxConns = conns })
	owner := e.user("olga", false, "user")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	doc := e.textPDF(files.User{ID: owner.ID, Username: "olga"}, "/Lease.pdf", "Lease")
	ready := func() string {
		_, tk := oneSigner(t, oc, doc, "Lee", "lee@example.org", "link")
		must(t, anon.do("POST", "/api/v1/sign/"+tk+"/consent", nil), 200)
		return tk
	}
	// press signs with every link at once; how many did, and how many were
	// told it was done already.
	press := func(tokens []string) (signed, already int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		errs := make(chan error, len(tokens))
		var start sync.WaitGroup
		start.Add(1)
		for _, tk := range tokens {
			ls, err := e.app.Signing.SignerByLink(ctx, tk, signing.Visitor{})
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				start.Wait()
				_, err := e.app.Signing.SignAsSigner(ctx, ls, signing.SignerInput{Signature: signaturePNG(), Source: "drawn"}, signing.Client{})
				errs <- err
			}()
		}
		start.Done()
		for range tokens {
			select {
			case err := <-errs:
				switch {
				case err == nil:
					signed++
				case errors.Is(err, signing.ErrAlreadyDone):
					already++
				default:
					t.Errorf("signing: %v", err)
				}
			case <-time.After(5 * time.Minute):
				t.Fatal("they wait for each other's database connections")
			}
		}
		return signed, already
	}
	one := ready()
	var same []string
	for range 3 * conns {
		same = append(same, one)
	}
	if signed, already := press(same); signed != 1 || already != len(same)-1 {
		t.Fatalf("one link pressed %d times: signed %d, already signed %d", len(same), signed, already)
	}
	var each []string
	for range conns + 2 {
		each = append(each, ready())
	}
	if signed, _ := press(each); signed != len(each) {
		t.Fatalf("%d links: signed %d", len(each), signed)
	}
	if un, err := e.app.Signing.Unfinished(t.Context()); err != nil || len(un) != 0 {
		t.Fatalf("unfinished: %+v %v", un, err)
	}
	// What signed keeps no key, and what was refused left no certificate.
	var certs, keys int
	if err := e.app.Pool.QueryRow(t.Context(), "SELECT count(*), count(*) FILTER (WHERE length(key_sealed) > 0) FROM signing_certs WHERE kind = 'signer'").Scan(&certs, &keys); err != nil {
		t.Fatal(err)
	}
	if certs != 1+len(each) || keys != 0 {
		t.Errorf("%d signer certificates, %d with a key; want %d and none", certs, keys, 1+len(each))
	}
}

// Many requests sent at the same moment, then a signer added to each: the
// engine takes them a few at a time, and those waiting for it do not hold
// every database connection meanwhile.
func TestSigningManySentAtOnce(t *testing.T) {
	const conns, sends = 8, 24
	e, _, _ := signingEnv(t, func(c *config.Config) { c.DatabaseMaxConns = conns })
	owner := e.user("olga", false, "user")
	u := signing.User{ID: owner.ID, Username: "olga"}
	doc := e.textPDF(files.User{ID: owner.ID, Username: "olga"}, "/Lease.pdf", "Lease")
	field := func(y float64) []signing.NewSignField {
		return []signing.NewSignField{{Kind: "signature", Box: signing.PageBox{Page: 1, X: 60, Y: y, W: 180, H: 50}}}
	}
	ids := make([]int64, sends)
	// together runs do for each of them at once, and looks meanwhile how
	// often no connection is left.
	together := func(what string, do func(i int) error) {
		t.Helper()
		errs := make(chan error, sends)
		for i := range sends {
			go func() { errs <- do(i) }()
		}
		looks, none := 0, 0
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for left := sends; left > 0; {
			select {
			case err := <-errs:
				if left--; err != nil {
					t.Errorf("%s: %v", what, err)
				}
			case <-tick.C:
				looks++
				if e.app.Pool.Stat().AcquiredConns() >= conns {
					none++
				}
			}
		}
		t.Logf("%s: no connection left in %d of %d looks", what, none, looks)
		if none > looks*3/4 { // about half on a busy machine with -race
			t.Errorf("%s: no connection left in %d of %d looks", what, none, looks)
		}
	}
	together("sending", func(i int) error {
		r, err := e.app.Signing.Create(t.Context(), u, signing.NewSignRequest{FileID: doc.ID, Fields: field(600),
			Signers: []signing.NewRequestSigner{{Name: "Lee", Email: "lee@example.org", Verify: "link"}}}, signing.Client{})
		ids[i] = r.ID
		return err
	})
	together("adding a signer", func(i int) error {
		_, err := e.app.Signing.AddSigner(t.Context(), u, ids[i], signing.LateSigner{Fields: field(500),
			Signer: signing.NewRequestSigner{Name: "Kim", Email: "kim@example.org", Verify: "link"}}, signing.Client{})
		return err
	})
}

// The closing work tried again, here because the sender has no room for
// their copies, tells a signer once that everyone has signed.
func TestSigningToldOnce(t *testing.T) {
	e, _, _ := signingEnv(t)
	owner := e.user("olga", false, "user")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	doc := e.textPDF(files.User{ID: owner.ID, Username: "olga"}, "/Lease.pdf", "Lease")
	_, toks := twoSigners(t, oc, doc, map[string]any{
		"signers": []any{map[string]any{"username": "olga", "verify": "link"}, map[string]any{"name": "Carol", "email": "carol@example.org", "verify": "link"}}})
	if err := e.app.Files.SetUserQuota(t.Context(), audit.Actor{Name: "test"}, owner.ID, 1); err != nil {
		t.Fatal(err)
	}
	consentAndSign(t, anon, toks[0])
	consentAndSign(t, anon, toks[1])
	for range 3 {
		if err := e.app.Signing.Sweep(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	var told int
	if err := e.app.Pool.QueryRow(t.Context(), "SELECT count(*) FROM notifications WHERE user_id = $1 AND subject LIKE 'Signed by everyone%'", owner.ID).Scan(&told); err != nil {
		t.Fatal(err)
	}
	if told != 1 {
		t.Errorf("told %d times", told)
	}
}

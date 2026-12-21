package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/mailapp"
	"hearth/internal/mailprov"
)

// A client may reconnect as soon as Mail receives the notification. Check
// the committed owner and passwords then, even if web Mail cannot connect.
func TestMailOwnershipSignins(t *testing.T) {
	runMailOwnershipSignins(t, false)
}

func TestMailOwnershipCanceledAfterCommit(t *testing.T) {
	runMailOwnershipSignins(t, true)
}

// ownershipEnv serves the directory and phone password calls locally.
func ownershipEnv(t *testing.T, ended *endSigninsStandIn, password func(http.ResponseWriter, []byte)) *env {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer provisioning-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/hearth/end-sign-ins":
			ended.ServeHTTP(w, r)
		case "/jmap/session":
			_, _ = io.WriteString(w, `{"capabilities":{"urn:ietf:params:jmap:core":{"maxObjectsInGet":500,"maxObjectsInSet":500},"urn:hearth-mail:jmap":{}},"primaryAccounts":{"urn:hearth-mail:jmap":"admin"}}`)
		case "/jmap/":
			body, _ := io.ReadAll(r.Body)
			if bytes.Contains(body, []byte("x:Domain/query")) {
				_, _ = io.WriteString(w, `{"methodResponses":[["x:Domain/query",{"ids":["domain"]},"0"]]}`)
			} else if bytes.Contains(body, []byte("x:Account/query")) {
				_, _ = io.WriteString(w, `{"methodResponses":[["x:Account/query",{"ids":["shop"]},"0"]]}`)
			} else if bytes.Contains(body, []byte("x:Account/get")) {
				_, _ = io.WriteString(w, `{"methodResponses":[["x:Account/get",{"list":[{"id":"shop","@type":"User","name":"shop","domainId":"domain","emailAddress":"shop@example.org"}]},"0"]]}`)
			} else if bytes.Contains(body, []byte("x:AppPassword/set")) {
				password(w, body)
			} else {
				_, _ = io.WriteString(w, `{"methodResponses":[["x:Account/set",{"updated":{"shop":null}},"u"]]}`)
			}
		case "/api/hearth/account-password":
			_, _ = io.WriteString(w, `{"format":"argon2id","hash":"$argon2id$v=19$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0$a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20,
			ProvisionURL: server.URL, ProvisionToken: "provisioning-key"}
		c.MailChannel = config.MailChannel{Listen: "127.0.0.1:0", Key: channelKey}
	})
}

func runMailOwnershipSignins(t *testing.T, interrupt bool) {
	t.Helper()
	const address = "shop@example.org"
	var revoked atomic.Int32
	ended := &endSigninsStandIn{}
	e := ownershipEnv(t, ended, func(w http.ResponseWriter, body []byte) {
		if !bytes.Contains(body, []byte(`"accountId":"shop"`)) || !bytes.Contains(body, []byte(`"destroy":["old-phone"]`)) {
			t.Error("unexpected phone credential revoked")
		}
		revoked.Add(1)
		_, _ = io.WriteString(w, `{"methodResponses":[["x:AppPassword/set",{"destroyed":["old-phone"]},"0"]]}`)
	})
	ctx, actor := t.Context(), audit.Actor{Name: "test"}
	ada, bea := e.user("ada", false, "user"), e.user("bea", false, "user")
	move, cancel := context.WithCancel(ctx)
	defer cancel()
	var phoneID atomic.Int64
	expect := func(owner, imported int64) {
		ended.mu.Lock()
		defer ended.mu.Unlock()
		ended.onEnd = func() {
			got, err := e.app.Mail.SigninOwner(ctx, address)
			if err != nil || got.UserID != owner {
				t.Errorf("at notification: owner %d, want %d: %v", got.UserID, owner, err)
			}
			var tokens, kept int64
			err = e.app.Pool.QueryRow(ctx, `SELECT count(token_hash), coalesce(max(user_id) FILTER (WHERE password_hash IS NOT NULL),0)
				FROM app_passwords WHERE mailbox_id IS NOT NULL`).Scan(&tokens, &kept)
			if err != nil || tokens != 0 || kept != imported {
				t.Errorf("at notification: %d old tokens, imported owner %d, want 0 and %d: %v", tokens, kept, imported, err)
			}
			if owner != 0 {
				// A password made immediately by the new owner must survive cleanup.
				var id int64
				err := e.app.Pool.QueryRow(ctx, `INSERT INTO app_passwords(user_id,name,scope,mailbox_id,token_hash)
					VALUES ($1,'Phone','mail',$2,sha256($1::bigint::text::bytea)) RETURNING id`, owner, got.MailboxID).Scan(&id)
				if err != nil {
					t.Error(err)
				}
				phoneID.Store(id)
				if interrupt && owner == bea.ID {
					// The transaction committed. Only the caller goes away.
					cancel()
				}
			}
		}
	}
	assign := func(id int64, want ...string) {
		t.Helper()
		request := ctx
		if id == bea.ID {
			request = move
		}
		if _, err := e.app.MailProv.Assign(request, actor, "shop", id); err != nil && !(interrupt && id == bea.ID && errors.Is(err, context.Canceled)) {
			t.Fatal(err)
		}
		if got := ended.take(); !slices.Equal(got, want) {
			t.Fatalf("assignment to %d notified %v, want %v", id, got, want)
		}
		var phone int64
		if err := e.app.Pool.QueryRow(ctx, `SELECT user_id FROM app_passwords
			WHERE id=$1 AND token_hash=sha256(user_id::text::bytea)`, phoneID.Load()).Scan(&phone); err != nil || phone != id {
			t.Fatalf("phone password after assignment: owner %d, want %d: %v", phone, id, err)
		}
	}
	expect(ada.ID, 0)
	assign(ada.ID, address)
	assign(ada.ID) // same owner
	if interrupt {
		// Only this fixture's old connection and its phone profile.
		_, err := e.app.Pool.Exec(ctx, `INSERT INTO mail_accounts(user_id,kind,auth,server,username,secret,native,owned)
			VALUES ($1,'jmap','password',$2,$3,'\x00',true,true)`, ada.ID, e.cfg.Mailboxes.ProvisionURL, address)
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.app.Pool.Exec(ctx, `INSERT INTO mail_device_passwords(app_password_id,address,remote_account,credential_id)
			VALUES ($1,$2,'shop','old-phone')`, phoneID.Load(), address)
		if err != nil {
			t.Fatal(err)
		}
	}
	expect(bea.ID, bea.ID)
	assign(bea.ID, address)
	if interrupt {
		if move.Err() != context.Canceled {
			t.Fatal("move request was not canceled during the notification")
		}
		if others, err := e.app.Mail.ConnectedBy(ctx, address, bea.ID); err != nil || len(others) != 0 {
			t.Errorf("former connections after move: %v, %v", others, err)
		}
		var left int
		err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM mail_device_passwords WHERE address=$1`, address).Scan(&left)
		if err != nil || left != 0 || revoked.Load() != 1 {
			t.Errorf("former phone credentials: %d left, %d revocations, %v", left, revoked.Load(), err)
		}
	}
	expect(0, 0)
	if err := e.app.MailProv.Unassign(ctx, actor, "shop"); err != nil {
		t.Fatal(err)
	}
	if got := ended.take(); !slices.Equal(got, []string{address}) {
		t.Fatalf("unassignment notified %v", got)
	}
}

// Hold the old phone's reply until the ownership change has finished.
// On a move the new phone joins as soon as the server sees the change,
// while the old connection is still being cleaned up.
func TestMailOwnershipProfileInFlight(t *testing.T) {
	for _, change := range []string{"move", "unassign"} {
		t.Run(change, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			issuing, release := make(chan struct{}), make(chan struct{})
			var revoked atomic.Int32
			ended := &endSigninsStandIn{}
			e := ownershipEnv(t, ended, func(w http.ResponseWriter, body []byte) {
				switch {
				case bytes.Contains(body, []byte(`"destroy":["late"]`)):
					if revoked.Add(1) == 1 && change == "unassign" {
						w.WriteHeader(http.StatusServiceUnavailable) // the sweep must finish it
						return
					}
					_, _ = io.WriteString(w, `{"methodResponses":[["x:AppPassword/set",{"destroyed":["late"]},"0"]]}`)
				case bytes.Contains(body, []byte("Phone profile (old)")):
					close(issuing)
					select {
					case <-release:
					case <-ctx.Done():
						return
					}
					_, _ = io.WriteString(w, `{"methodResponses":[["x:AppPassword/set",{"created":{"p":{"id":"late","secret":"fixture"}}},"0"]]}`)
				case bytes.Contains(body, []byte("Phone profile (new)")):
					_, _ = io.WriteString(w, `{"methodResponses":[["x:AppPassword/set",{"created":{"p":{"id":"current","secret":"fixture"}}},"0"]]}`)
				default:
					t.Error("unexpected phone password change")
					http.Error(w, "unexpected", http.StatusBadRequest)
				}
			})
			const address = "shop@example.org"
			phone := func(userID int64, device string) func() error {
				t.Helper()
				var account, profile int64
				err := e.app.Pool.QueryRow(ctx, `INSERT INTO mail_accounts(user_id,kind,auth,server,username,secret,native,owned)
					VALUES ($1,'jmap','password',$2,$3,'\x00',true,true) RETURNING id`, userID, e.cfg.Mailboxes.ProvisionURL, address).Scan(&account)
				if err != nil {
					t.Fatal(err)
				}
				err = e.app.Pool.QueryRow(ctx, `INSERT INTO app_passwords(user_id,name,token_hash)
					VALUES ($1,'Profile',sha256($1::bigint::text::bytea)) RETURNING id`, userID).Scan(&profile)
				if err != nil {
					t.Fatal(err)
				}
				return func() error {
					boxes, err := e.app.MailProv.DeviceMailboxes(ctx, mailapp.User{ID: userID},
						mailprov.ProfilePassword{ID: profile, Scope: "dav"}, []int64{account}, device)
					if (err != nil && len(boxes) != 0) || (err == nil && (len(boxes) != 1 || boxes[0].Address != address)) {
						t.Errorf("phone %s returned %d mailboxes, err %v", device, len(boxes), err)
					}
					return err
				}
			}
			ada := e.user("ada", false, "user")
			_, err := e.app.Pool.Exec(ctx, `INSERT INTO mail_provisioned(user_id,address,remote_id,assigned) VALUES ($1,$2,'shop',true)`, ada.ID, address)
			if err != nil {
				t.Fatal(err)
			}
			old := phone(ada.ID, "old")
			out := make(chan error, 1)
			go func() { out <- old() }()
			select {
			case <-issuing:
			case err := <-out:
				t.Fatalf("profile ended before issuance: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			actor := audit.Actor{Name: "test"}
			if change == "move" {
				bea := e.user("bea", false, "user")
				current := phone(bea.ID, "new")
				ended.mu.Lock()
				ended.onEnd = func() {
					if err := current(); err != nil {
						t.Errorf("new phone: %v", err)
					}
				}
				ended.mu.Unlock()
				_, err = e.app.MailProv.Assign(ctx, actor, "shop", bea.ID)
			} else {
				err = e.app.MailProv.Unassign(ctx, actor, "shop")
			}
			close(release)
			result := <-out
			if err != nil {
				t.Fatal(err)
			}
			if !errors.Is(result, mailprov.ErrNotOffered) || revoked.Load() != 1 {
				t.Errorf("old phone: %v, %d immediate revocations", result, revoked.Load())
			}
			if change == "unassign" {
				if err := e.app.MailProv.SweepDevicePasswords(ctx); err != nil || revoked.Load() != 2 {
					t.Errorf("sweep: %v, %d revocation attempts", err, revoked.Load())
				}
			}
			var stale, current int
			err = e.app.Pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE credential_id='late'),
				count(*) FILTER (WHERE credential_id='current' AND app_password_id IS NOT NULL)
				FROM mail_device_passwords WHERE address=$1`, address).Scan(&stale, &current)
			if err != nil || stale != 0 || (change == "move" && current != 1) {
				t.Errorf("phone records: %d late, %d current: %v", stale, current, err)
			}
		})
	}
}

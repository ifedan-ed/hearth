package httpapi_test

import (
	"context"
	"strings"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/mailprov"
)

// What the reconcile's tests need to know of how this Hearth marks its
// mailboxes and switches the reconcile on, in one place.

// reconcileOn is a settings body with the reconcile's own switch on
// ("a mailbox for each new member" alone never starts it).
func reconcileOn(body map[string]any) map[string]any {
	body["reconcile"] = true
	return body
}

// markFor is the mark (externalId) this Hearth puts on a person's
// mailbox: "hearth:<instance>:<user id>", the instance being this
// install's id (hearth_instance) without its dashes.
func markFor(t *testing.T, e *env, userID int64) string {
	t.Helper()
	// Through the store's own query, which makes the row where a test
	// database emptied it, as Hearth does.
	inst, err := store.New(e.app.Pool).InstanceID(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return mailprov.MarkOf(strings.ReplaceAll(inst, "-", ""), userID)
}

// markIn is the mark another install (instance) puts on its mailbox.
func markIn(instance string, userID int64) string { return mailprov.MarkOf(instance, userID) }

// oldMark is the mark arrival provisioning wrote before the instance
// part: test data for accounts from before this Hearth's own marks.
func oldMark(userID int64) string { return mailprov.OldMark(userID) }

// asBeforeQuotas makes a person's row look as rows made before 00193
// do: no quota of their own recorded, and the mailbox's quota on the
// server never read.
func asBeforeQuotas(t *testing.T, e *env, userID int64) {
	t.Helper()
	if _, err := e.app.Pool.Exec(context.Background(), "UPDATE mail_provisioned SET quota_mb = NULL, quota_read = false WHERE user_id = $1", userID); err != nil {
		t.Fatal(err)
	}
}

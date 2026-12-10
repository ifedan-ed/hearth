package httpapi_test

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
)

// TestReadAudit: with no policy nothing is gathered; under a group's
// "Audit reads" its members' opens and downloads (the web, WebDAV) are
// written in a batch with the file's name, and nobody else's; the admin
// lists them by person, exports the reads and the log as CSV and JSON
// Lines (each export recorded, the log's with its hash chain, which
// verifies on its own), and the kept days prune older entries, the log
// only up to a day's anchor, the prune itself recorded and the chain
// still verifying from that anchor.
func TestReadAudit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "user")
	e.user("clerk", false, "user")
	ward := groupID(t, e, "Ward 4")
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, nurse.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	c := e.client()
	must(t, c.signin("nurse", pw), 200)
	clerk := e.client()
	must(t, clerk.signin("clerk", pw), 200)
	for _, w := range []*client{c, clerk} {
		must(t, w.put("/chart.txt", "pulse 72"), 200)
	}
	ra := e.app.ReadAudit
	reads := func(q string) []any {
		ra.Flush(ctx)
		return must(t, admin.do("GET", "/api/v1/admin/audit/reads"+q, nil), 200).body["reads"].([]any)
	}
	get := func(w *client, q string) { must(t, w.do("GET", "/api/v1/files/content?path=%2Fchart.txt"+q, nil), 200) }

	// No policy: nothing gathered.
	ra.Refresh(ctx)
	get(c, "&download=true")
	if r := reads(""); len(r) != 0 {
		t.Fatalf("reads with no policy: %v", r)
	}

	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "auditReads": true})
	ra.Refresh(ctx)
	get(c, "&download=true")
	get(c, "")
	get(c, "") // the same read again in one batch is one entry
	get(clerk, "&download=true")
	ap := must(t, c.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "laptop"}), 200)
	dav := e.client()
	dav.origin, dav.basic = "", []string{"nurse", ap.body["secret"].(string)}
	if res, _ := dav.raw("GET", "/remote.php/dav/files/nurse/chart.txt", nil, nil); res.StatusCode != 200 {
		t.Fatalf("WebDAV GET: %d", res.StatusCode)
	}
	list := reads("")
	actions := map[string]int{}
	for _, r := range list {
		r := r.(map[string]any)
		if r["username"] != "nurse" || r["kind"] != "file" || r["targetName"] != "chart.txt" {
			t.Fatalf("a read: %v", r)
		}
		actions[r["action"].(string)]++
	}
	// Downloaded by the web and by WebDAV were one batch: one entry.
	if actions["downloaded"] != 1 || actions["opened"] != 1 {
		t.Fatalf("reads: %v", list)
	}
	if r := reads("?username=clerk"); len(r) != 0 {
		t.Fatalf("clerk's reads, not covered: %v", r)
	}
	if r := reads("?username=nurse&kind=mail"); len(r) != 0 {
		t.Fatalf("by kind: %v", r)
	}
	// A mail request the audit could read otherwise than the mail server
	// (a repeated key, "methodCalls" in another letter case) is refused
	// while reads are audited, before it reaches any mailbox: it could
	// keep the reads it makes out of the audit.
	for _, body := range []string{
		`{"methodCalls":[["Email/get",{"ids":["m1"],"fetchTextBodyValues":true},"g"]],"methodcalls":[]}`,
		`{"methodCalls":[["Email/get",{"ids":["m1"],"ids":[],"fetchTextBodyValues":true},"g"]]}`,
	} {
		if r := c.do("POST", "/api/v1/mail/accounts/1/jmap", []byte(body)); r.status != 400 || r.code() != "ambiguous_request" {
			t.Fatalf("an ambiguous mail request under the audit: %d %s", r.status, r.raw)
		}
	}

	// Exports: CSV and JSON Lines, each recorded first.
	day := time.Now().UTC().Format(time.DateOnly)
	res, b := admin.raw("GET", "/api/v1/admin/audit/export?what=reads&format=csv&from="+day+"&to="+day, nil, nil)
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("csv: %d %s", res.StatusCode, b)
	}
	recs, err := csv.NewReader(strings.NewReader(string(b))).ReadAll()
	if err != nil || len(recs) != 3 || recs[0][3] != "username" || recs[1][3] != "nurse" {
		t.Fatalf("csv rows: %v %v", recs, err)
	}
	res, b = admin.raw("GET", "/api/v1/admin/audit/export?what=log&format=jsonl&from="+day+"&to="+day, nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("jsonl: %d %s", res.StatusCode, b)
	}
	exported := 0
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		var row map[string]any
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			t.Fatalf("a line: %q", sc.Text())
		}
		if row["action"] == audit.AuditExported {
			exported++
		}
	}
	if exported != 2 {
		t.Fatalf("exports recorded: %d", exported)
	}
	// The export carries the hash chain and verifies on its own.
	if rep, _, err := audit.VerifyLines(strings.NewReader(string(b))); err != nil || !rep.OK || rep.Checked == 0 {
		t.Fatalf("the export's chain: %+v %v", rep, err)
	}
	must(t, admin.do("GET", "/api/v1/admin/audit/export?what=reads&from="+day+"&to=2000-01-01", nil), 422)
	must(t, c.do("GET", "/api/v1/admin/audit/export?what=reads&from="+day+"&to="+day, nil), 403)

	// Kept for a day: older entries go, and the prune says so.
	must(t, admin.do("PUT", "/api/v1/admin/audit/settings", map[string]any{"keepDays": 1}), 204)
	if r := must(t, admin.do("GET", "/api/v1/admin/audit/settings", nil), 200); r.body["keepDays"] != float64(1) {
		t.Fatal(r.raw)
	}
	if _, err := e.app.Pool.Exec(ctx, `UPDATE audit_reads SET at = now() - interval '3 days' WHERE action = 'opened'`); err != nil {
		t.Fatal(err)
	}
	// The log's entries so far made old, sealed, with an anchor five days
	// back at their head: the prune cuts the log at that anchor only.
	if r := must(t, admin.do("POST", "/api/v1/admin/audit/verify", nil), 200); r.body["ok"] != true {
		t.Fatalf("verify: %s", r.raw)
	}
	if _, err := ra.Chain().Seal(ctx); err != nil { // the verify's own entry too
		t.Fatal(err)
	}
	var sealed int64
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM audit_log`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	conn, err := e.app.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `SET session_replication_role = replica;
		UPDATE audit_log SET at = now() - interval '6 days';
		INSERT INTO audit_anchors (day, seq, hash) SELECT current_date - 5, chain_seq, hash FROM audit_log ORDER BY chain_seq DESC LIMIT 1;
		SET session_replication_role = origin`); err != nil {
		t.Fatal(err)
	}
	conn.Release()
	logs, gone, err := ra.Prune(ctx)
	if err != nil || gone != 1 || logs != sealed {
		t.Fatalf("pruned %d reads (%d of %d log): %v", gone, logs, sealed, err)
	}
	if r := must(t, admin.do("POST", "/api/v1/admin/audit/verify", nil), 200); r.body["ok"] != true || r.body["first"] != float64(sealed+1) {
		var dump string
		_ = e.app.Pool.QueryRow(ctx, `SELECT (SELECT string_agg(day || '@' || seq, ',' ORDER BY seq) FROM audit_anchors) || ' / ' ||
			(SELECT string_agg(chain_seq || ':' || action, ',' ORDER BY chain_seq) FROM audit_log)`).Scan(&dump)
		t.Fatalf("verify after the prune: %s (sealed %d; anchors / log: %s)", r.raw, sealed, dump)
	}
	if r := reads(""); len(r) != 1 || r[0].(map[string]any)["action"] != "downloaded" {
		t.Fatalf("after the prune: %v", r)
	}
	entries := must(t, admin.do("GET", "/api/v1/admin/audit?prefix=admin.", nil), 200).body["entries"].([]any)
	if entries[0].(map[string]any)["action"] != audit.AuditVerified || entries[1].(map[string]any)["action"] != audit.AuditPruned {
		t.Fatalf("the prune and the check not recorded: %v %v", entries[0], entries[1])
	}

	// The policy removed: nothing more is gathered.
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/"+itoa(ward), nil), 204)
	ra.Refresh(ctx)
	get(c, "&download=true")
	if r := reads(""); len(r) != 1 {
		t.Fatalf("after the policy: %v", r)
	}
}

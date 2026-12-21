//go:build dbprobe

package probe

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// TestProbeApprovedSpaceFiles uses the same documents for the approval
// backfill, a reader's folder and the pending requests of an approver.
// On an assigned test machine only, as in doc.go, with -run '^TestProbeApprovedSpaceFiles$'.
func TestProbeApprovedSpaceFiles(t *testing.T) {
	ctx := context.Background()
	pool, _ := testenv.FreshDatabase(t)
	migrate := func(version int64) {
		t.Helper()
		start := time.Now()
		if err := db.MigrateTo(ctx, pool, version); err != nil {
			t.Fatal(err)
		}
		t.Logf("migration up to %05d took %s", version, time.Since(start).Round(time.Millisecond))
	}
	seed, drafts, ok := strings.Cut(scaleFixture(t, "spaces"), "-- Apply migration 242 here in TestProbeApprovedSpaceFiles.")
	if !ok {
		t.Fatal("missing migration boundary in spaces.sql")
	}
	migrate(241)
	fillAccounts(t, pool)
	exec(t, pool, seed)
	migrate(242)
	exec(t, pool, drafts)
	r := &probeRead{Pool: pool}
	q := store.New(r)
	checkApprovedFiles(t, r, q)

	migrate(244)
	requests, submit, ok := strings.Cut(scaleFixture(t, "approvals"), "-- Apply migration 245 here in TestProbeApprovedSpaceFiles.")
	if !ok {
		t.Fatal("missing migration boundary in approvals.sql")
	}
	exec(t, pool, requests)
	exec(t, pool, "VACUUM (ANALYZE) space_approvals, space_approval_responses")
	var user int64
	if err := pool.QueryRow(ctx, "SELECT min(id) FROM users").Scan(&user); err != nil {
		t.Fatal(err)
	}
	var beforeIDs []int64
	if err := pool.QueryRow(ctx, `SELECT array_agg(id ORDER BY (status = 'pending') DESC, id DESC)
		FROM (`+oldMyApprovals+`) a`, user).Scan(&beforeIDs); err != nil {
		t.Fatal(err)
	}
	var beforeCount int64
	if err := pool.QueryRow(ctx, oldCountMyPendingApprovals, user).Scan(&beforeCount); err != nil {
		t.Fatal(err)
	}
	if len(beforeIDs) != 200 || beforeCount != 45 {
		t.Fatalf("fixture returned %d approvals and %d pending, want 200 and 45", len(beforeIDs), beforeCount)
	}
	r.sql, r.args = oldMyApprovals, []any{user}
	r.measure(t, "MyApprovals before 245")
	r.sql = oldCountMyPendingApprovals
	r.measure(t, "CountMyPendingApprovals before 245")

	migrate(245)
	var scopes []int64
	if err := pool.QueryRow(ctx, `SELECT ARRAY(SELECT c.id FROM acl_scopes c
		JOIN acl_grants g ON g.scope_id = c.id JOIN spaces s ON s.id = c.space_id
		WHERE s.slug = 'dbscale-approvals' AND g.kind = 'user' AND g.principal_id = $1 AND g.level = 3)`, user).Scan(&scopes); err != nil {
		t.Fatal(err)
	}
	if len(scopes) == 0 {
		t.Fatal("test approver has no full-control scope")
	}
	var spaceID int64
	var signers []int64
	if err := pool.QueryRow(ctx, `SELECT space_id, ARRAY(SELECT id FROM users ORDER BY id LIMIT 20)
		FROM acl_scopes WHERE id=$1`, scopes[0]).Scan(&spaceID, &signers); err != nil {
		t.Fatal(err)
	}
	levels, err := q.ItemSignOffLevels(ctx, store.ItemSignOffLevelsParams{ScopeID: scopes[0], SpaceID: spaceID, Ids: signers})
	if err != nil || len(levels) != 20 {
		t.Fatalf("got %d signers, want 20: %v", len(levels), err)
	}
	for _, row := range levels {
		if row.Level != 3 || !slices.Contains(signers, row.UserID) {
			t.Fatalf("unexpected signer %+v", row)
		}
	}
	r.measure(t, "ItemSignOffLevels 20 signers")
	legacy, err := q.CountMyPendingApprovals(ctx, store.CountMyPendingApprovalsParams{
		UserID: user, FullScopes: scopes, EditScopes: scopes, ReadScopes: scopes,
	})
	if err != nil || legacy != 0 {
		t.Fatalf("unbound file decisions got %d pending, %v", legacy, err)
	}
	exec(t, pool, submit)
	rows, err := q.MyApprovals(ctx, store.MyApprovalsParams{
		UserID: user, ReadScopes: scopes, EditScopes: scopes, FullScopes: scopes,
	})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, len(rows))
	answered := make(map[int64]bool)
	for i, row := range rows {
		ids[i] = row.ID
		if row.FileName == "" || row.FilePath == "" {
			t.Fatalf("approval %d lost its library file", row.ID)
		}
		if row.Status == "pending" && !row.Answered && slices.Contains(row.Approvers, user) && !row.CanDecide {
			t.Fatalf("full control lost the decision on approval %d", row.ID)
		}
		if row.Status != "pending" || row.TargetID%2 == 0 {
			answered[row.ID] = true
		}
	}
	if !slices.Equal(ids, beforeIDs) {
		t.Fatal("the ordered approvals changed after migration 245")
	}
	// Both the inbox and the badge should look up only the candidate
	// requests' targets, even if the user's scope requires file history.
	indexed := []string{"space_approvals", "space_approval_responses", "fs_entries", "file_versions", "space_doc_meta", "space_approved_files"}
	r.measure(t, "MyApprovals after 245", indexed...)
	count, err := q.CountMyPendingApprovals(ctx, store.CountMyPendingApprovalsParams{
		UserID: user, ReadScopes: scopes, EditScopes: scopes, FullScopes: scopes,
	})
	if err != nil || count != beforeCount {
		t.Fatalf("pending after 245 got %d, %v, want %d", count, err, beforeCount)
	}
	r.measure(t, "CountMyPendingApprovals after 245", indexed...)
	responses, err := q.ApprovalResponsesFor(ctx, ids)
	if err != nil || len(responses) == 0 || len(responses) != len(answered) {
		t.Fatalf("got %d responses for a full page, %v, want %d", len(responses), err, len(answered))
	}
	for _, response := range responses {
		if !answered[response.ApprovalID] {
			t.Fatalf("unexpected or repeated response for %d", response.ApprovalID)
		}
		delete(answered, response.ApprovalID)
	}
	r.measure(t, "ApprovalResponsesFor 200 requests", "space_approval_responses")

	// With read access only, the requester still sees their own requests
	// for visible documents. The oldest matching version must qualify.
	// Scope lists above the person's level are nil in the service. pgx
	// encodes them as NULL, so the decision flag still needs a boolean.
	own, err := q.MyApprovals(ctx, store.MyApprovalsParams{
		UserID: user, ReadScopes: scopes,
	})
	if err != nil {
		t.Fatal(err)
	}
	foundHistory, foundAssigned := false, false
	for _, row := range own {
		if row.RequestedBy == nil || *row.RequestedBy != user || row.TargetID%20 == 0 || row.TargetID%20 == 19 {
			t.Fatalf("read-only access exposed approval %d", row.ID)
		}
		if row.CanDecide {
			t.Fatalf("read-only access granted a content decision on approval %d", row.ID)
		}
		if row.Status == "pending" && !row.Answered && slices.Contains(row.Approvers, user) {
			foundAssigned = true
		}
		foundHistory = foundHistory || row.TargetID%20 == 18
	}
	if !foundHistory {
		t.Fatal("read-only access lost a request for a file with approved history")
	}
	if !foundAssigned {
		t.Fatal("fixture did not include a requester still listed as an approver")
	}
	r.measure(t, "MyApprovals read-only", indexed...)
	count, err = q.CountMyPendingApprovals(ctx, store.CountMyPendingApprovalsParams{UserID: user, ReadScopes: scopes})
	if err != nil || count != 0 {
		t.Fatalf("read-only access got %d content decisions, %v", count, err)
	}
	r.measure(t, "CountMyPendingApprovals read-only", indexed...)

	// With the same user and no remaining grants, neither read may
	// disclose the existence of the old requests.
	none := []int64{}
	hidden, err := q.MyApprovals(ctx, store.MyApprovalsParams{
		UserID: user, ReadScopes: none, EditScopes: none, FullScopes: none,
	})
	if err != nil || len(hidden) != 0 {
		t.Fatalf("without access got %d approvals, %v", len(hidden), err)
	}
	pending, err := q.CountMyPendingApprovals(ctx, store.CountMyPendingApprovalsParams{
		UserID: user, ReadScopes: none, EditScopes: none, FullScopes: none,
	})
	if err != nil || pending != 0 {
		t.Fatalf("without access got %d pending approvals, %v", pending, err)
	}
}

func checkApprovedFiles(t *testing.T, r *probeRead, q *store.Queries) {
	t.Helper()
	ctx := context.Background()
	var ids []int64
	if err := r.Pool.QueryRow(ctx, `SELECT ARRAY(SELECT file_id FROM space_doc_meta ORDER BY file_id LIMIT 200)`).Scan(&ids); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 200 {
		t.Fatalf("folder has %d files", len(ids))
	}
	sample := make(map[int64]int64)
	for _, id := range ids {
		sample[id%20] = id
	}
	for _, c := range []struct {
		name string
		ids  []int64
		want int
	}{
		{"current", []int64{sample[1]}, 1},
		{"changed etag", []int64{sample[14]}, 1},
		{"oldest version", []int64{sample[18]}, 1},
		{"thinned history", []int64{sample[19]}, 0},
		{"first approval pending", []int64{sample[0]}, 0},
		{"folder", ids, 180},
	} {
		rows, err := q.ApprovedSpaceFiles(ctx, c.ids)
		if err != nil || len(rows) != c.want {
			t.Fatalf("%s got %d rows, %v, want %d", c.name, len(rows), err, c.want)
		}
		seen := make(map[int64]bool)
		for _, row := range rows {
			var version int64
			switch row.ID % 20 {
			case 0, 19:
				t.Fatalf("%s exposed hidden file %d", c.name, row.ID)
			case 15, 16, 17:
				version = 25
			case 18:
				version = 1
			}
			if seen[row.ID] || !slices.Contains(c.ids, row.ID) || row.VersionID != version || row.Size != 1024 {
				t.Fatalf("%s returned an unexpected selection %+v", c.name, row)
			}
			seen[row.ID] = true
		}
		r.measure(t, "ApprovedSpaceFiles "+c.name, "fs_entries", "file_versions")
	}
}

// The two reads before 245, to compare on the same data and machine.
const oldMyApprovals = `SELECT a.*, s.title AS space_title, s.slug AS space_slug,
       COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS requester,
       EXISTS (SELECT 1 FROM space_approval_responses r WHERE r.approval_id = a.id AND r.user_id = $1::bigint)::boolean AS answered
FROM space_approvals a JOIN spaces s ON s.id = a.space_id LEFT JOIN users u ON u.id = a.requested_by
WHERE ($1::bigint = ANY(a.approvers) OR a.requested_by = $1::bigint)
  AND (a.status = 'pending' OR a.created_at > now() - interval '30 days')
ORDER BY (a.status = 'pending') DESC, a.id DESC LIMIT 200`

const oldCountMyPendingApprovals = `SELECT count(*) FROM space_approvals a
WHERE a.status = 'pending' AND $1::bigint = ANY(a.approvers)
  AND NOT EXISTS (SELECT 1 FROM space_approval_responses r WHERE r.approval_id = a.id AND r.user_id = $1::bigint)`

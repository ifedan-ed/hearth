package changes

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/kube/kubetest"
)

// The restore guard with its outside value in a ConfigMap
// (outside_kube.go), against the stand-in Kubernetes API. What both
// places share (G-small to G-alarm-once) runs in lineage_test.go for
// each; these are what only the API's versions and refusals bring.

// kubeWorld is a settled world whose outside value is in the stand-in
// API, and that API.
func kubeWorld(t *testing.T) (*world, *kubetest.Fake, map[string]string) {
	t.Helper()
	w := newWorld(t)
	api := kubetest.New(t, "hearth")
	w.outside = func() Outside { return KubeOutside(api.Client(t), "hearth-sync-guard", w.pool) }
	w.loseOutside = func() { api.Delete("hearth-sync-guard") }
	w.restart()
	ada := w.user("ada")
	c := w.client(ada, "home")
	writeN(w, ada, "a", 3)
	w.settle(c)
	return w, api, w.epochs()
}

// TestGKubeMade: the first check makes the ConfigMap, labelled to be left
// out of Velero's backups, holding the database's value as "current".
func TestGKubeMade(t *testing.T) {
	w, api, _ := kubeWorld(t)
	cm := api.Get("hearth-sync-guard")
	if cm == nil {
		t.Fatal("no ConfigMap after the first check")
	}
	var inDB string
	if err := w.pool.QueryRow(w.ctx, "SELECT value FROM sync_lineage").Scan(&inDB); err != nil {
		t.Fatal(err)
	}
	if cm.Data["current"] != inDB || cm.Data["next"] != "" || cm.Metadata.Labels["velero.io/exclude-from-backup"] != "true" {
		t.Fatalf("the ConfigMap: %+v, the database's value %q", cm, inDB)
	}
}

// TestGKubeConflictRetried: another writer moves the ConfigMap on (a new
// resourceVersion, the same value) between the check's read and its
// first write: the write is refused, the check reads again and finishes,
// and no new epochs are made. Seen failing with a write that named no
// version (the other writer's value written over).
func TestGKubeConflictRetried(t *testing.T) {
	w, api, before := kubeWorld(t)
	var patches atomic.Int32
	api.Before(func(method string) {
		if method == http.MethodPatch {
			if patches.Add(1) == 1 {
				api.Set("hearth-sync-guard", api.Get("hearth-sync-guard").Data)
			}
		}
	})
	renewed, err := w.feed.CheckLineage(w.ctx)
	if err != nil || renewed {
		t.Fatalf("a check whose first write was refused: renewed %v, %v", renewed, err)
	}
	if n := patches.Load(); n != 3 {
		t.Fatalf("%d patches; want the refused one and the two of the renewal", n)
	}
	sameEpochs(t, "a refused write retried", before, w.epochs())
	api.Before(nil)
	if renewed, err := w.feed.CheckLineage(w.ctx); err != nil || renewed {
		t.Fatalf("the next check: renewed %v, %v", renewed, err)
	}
}

// TestGKubeChangedUnderTheCheck: the ConfigMap given another value
// between the database's write and the renewal's last write: that last
// write is refused rather than written over it, and the check, reading
// again, finds a value that names neither of the database's: new epochs
// (in doubt, new epochs, G2).
func TestGKubeChangedUnderTheCheck(t *testing.T) {
	w, api, before := kubeWorld(t)
	var patches atomic.Int32
	api.Before(func(method string) {
		if method == http.MethodPatch {
			if patches.Add(1) == 2 {
				api.Set("hearth-sync-guard", map[string]string{"current": "someone else's"})
			}
		}
	})
	renewed, err := w.feed.CheckLineage(w.ctx)
	if err != nil || !renewed {
		t.Fatalf("the outside value changed during the check: renewed %v, %v", renewed, err)
	}
	after := w.epochs()
	for k, e := range before {
		if after[k] == e {
			t.Fatalf("storage %s kept its epoch", k)
		}
	}
	if v := api.Get("hearth-sync-guard").Data["current"]; v == "someone else's" {
		t.Fatal("the other value was never replaced by the renewal after the alarm")
	}
}

// TestGKubeForbidden: a service account the API refuses fails the check
// loudly, naming the object and the rights it needs; nothing is written
// and no new epochs are made (cmd/hearth serve stops on this at start).
// Seen failing when a refusal read as "no value" and made new epochs.
func TestGKubeForbidden(t *testing.T) {
	w, api, before := kubeWorld(t)
	api.Forbid(true)
	writes := api.Requests(http.MethodPatch) + api.Requests(http.MethodPost)
	renewed, err := w.feed.CheckLineage(w.ctx)
	if err == nil || renewed || !strings.Contains(err.Error(), "forbidden") || !strings.Contains(err.Error(), "ConfigMap hearth/hearth-sync-guard") ||
		!strings.Contains(err.Error(), "SYNC_RESTORE_GUARD_CONFIGMAP") {
		t.Fatalf("a refused service account: renewed %v, %v", renewed, err)
	}
	if api.Requests(http.MethodPatch)+api.Requests(http.MethodPost) != writes {
		t.Fatal("a write was tried after the refusal")
	}
	sameEpochs(t, "a refused service account", before, w.epochs())
}

// TestGKubeTurns: two processes of one instance (two pods, each with its
// own feed and its own client) take turns under the advisory lock: while
// one holds it, the other's check waits.
func TestGKubeTurns(t *testing.T) {
	w, _, _ := kubeWorld(t)
	other := w.outside()
	unlock, err := other.Lock(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := w.feed.CheckLineage(w.ctx); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("a check ran while another process held the turn: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatalf("the check after the turn was given back: %v", err)
	}
}

// TestGKubeUnlockBounded: an unlock the database does not answer within
// unlockTimeout (here a timeout too short for any answer, so the failure
// path runs) returns at once and closes its connection, which frees the
// lock: the next turn is taken.
func TestGKubeUnlockBounded(t *testing.T) {
	w, _, _ := kubeWorld(t)
	was := unlockTimeout
	unlockTimeout = time.Nanosecond
	t.Cleanup(func() { unlockTimeout = was })
	unlock, err := w.outside().Lock(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	unlock()
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("the unlock took %v", d)
	}
	unlockTimeout = was
	ctx, cancel := context.WithTimeout(w.ctx, 10*time.Second)
	defer cancel()
	again, err := w.outside().Lock(ctx)
	if err != nil {
		t.Fatalf("the lock after a failed unlock: %v", err)
	}
	again()
}

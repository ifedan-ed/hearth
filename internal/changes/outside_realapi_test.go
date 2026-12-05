package changes

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/kube"
)

// realKubePlace is the guard's "kubernetes" place on the real API of the
// cluster the test runs in (HEARTH_TEST_KUBE_REAL set), so the guard's
// tests (lineage_test.go) run against it as they do against the stand-in:
// a new ConfigMap for each world; losing it empties its keys (an empty
// ConfigMap holds no value, as an empty folder does). The pod's account
// needs get, create and patch on ConfigMaps of any name here.
func realKubePlace(t testing.TB, pool *pgxpool.Pool) (func() Outside, func()) {
	api, err := kube.InCluster()
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 6)
	rand.Read(b)
	name := "guard-test-" + hex.EncodeToString(b)
	return func() Outside { return KubeOutside(api, name, pool) }, func() {
		ctx := context.Background()
		cm, err := api.GetConfigMap(ctx, name)
		if errors.Is(err, kube.ErrNotFound) {
			return
		}
		if err == nil {
			_, err = api.PatchConfigMapData(ctx, name, cm.Metadata.ResourceVersion, map[string]*string{keyCurrent: nil, keyNext: nil})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestKubeOutsideRealAPI runs the ConfigMap place against a real
// Kubernetes API from inside a pod, with the pod's service account and
// the chart's Role (templates/restore-guard-rbac.yaml). Skipped unless
// HEARTH_TEST_KUBE_REAL names the ConfigMap; with
// HEARTH_TEST_KUBE_EXPECT=forbidden the pod's account has no Role and
// every call must fail loudly. With TEST_DATABASE_URL set as well, the
// guard's own tests run on the real API instead (realKubePlace) and this
// one, which needs the chart's Role by name, is skipped.
func TestKubeOutsideRealAPI(t *testing.T) {
	name := os.Getenv("HEARTH_TEST_KUBE_REAL")
	if name == "" || os.Getenv("TEST_DATABASE_URL") != "" {
		t.Skip("HEARTH_TEST_KUBE_REAL is not set (run in a pod of a real cluster)")
	}
	ctx := context.Background()
	api, err := kube.InCluster()
	if err != nil {
		t.Fatal(err)
	}
	place := KubeOutside(api, name, nil)
	if os.Getenv("HEARTH_TEST_KUBE_EXPECT") == "forbidden" {
		_, _, _, err := place.Read(ctx)
		if err == nil || !strings.Contains(err.Error(), "forbidden") {
			t.Fatalf("a service account without the Role: %v", err)
		}
		t.Logf("refused as expected: %v", err)
		return
	}
	if _, version, present, err := place.Read(ctx); err != nil || present || version != "" {
		t.Fatalf("before the first write: present %v, version %q, %v", present, version, err)
	}
	v1, err := place.Write(ctx, outside{Current: "a", Next: "b"}, "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := place.Write(ctx, outside{Current: "x"}, ""); !errors.Is(err, errOutsideMoved) {
		t.Fatalf("a second create: %v", err)
	}
	got, version, present, err := place.Read(ctx)
	if err != nil || !present || got != (outside{Current: "a", Next: "b"}) || version != v1 {
		t.Fatalf("read after create: %+v %q %v %v", got, version, present, err)
	}
	v2, err := place.Write(ctx, outside{Current: "b"}, v1)
	if err != nil || v2 == v1 {
		t.Fatalf("patch: %q, %v", v2, err)
	}
	if _, err := place.Write(ctx, outside{Current: "stale"}, v1); !errors.Is(err, errOutsideMoved) {
		t.Fatalf("a patch on a stale version: %v", err)
	}
	got, _, _, err = place.Read(ctx)
	if err != nil || got != (outside{Current: "b"}) {
		t.Fatalf("read after the refused patch: %+v %v", got, err)
	}
	cm, err := api.GetConfigMap(ctx, name)
	if err != nil || cm.Metadata.Labels["velero.io/exclude-from-backup"] != "true" {
		t.Fatalf("labels: %+v %v", cm.Metadata.Labels, err)
	}
	// The Role names this one object: another is refused.
	if _, _, _, err := KubeOutside(api, name+"-other", nil).Read(ctx); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("another ConfigMap's read: %v", err)
	}
	t.Logf("created at %s, patched to %s, stale patch refused, other object refused", v1, v2)
}

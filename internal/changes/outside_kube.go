package changes

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/kube"
)

// kubeOutside keeps the outside value in a ConfigMap of the pod's own
// namespace (SYNC_RESTORE_GUARD kubernetes; outside.go). The object is
// made by the first check, with the label that keeps it out of Velero's
// backups, and from then on only patched: its keys "current" and "next"
// are the outside value, its resourceVersion the version every write
// names, so a write never lands over a value it did not read.
//
// Why it is outside every restore: it is neither in Postgres nor in the
// file store, and it is no part of the chart's release (Helm does not
// make it, so a rollback or a reinstall leaves it). A backup of the
// namespace must leave it out (the label for Velero; the same for any
// other tool), exactly as the host's backup leaves out SYNC_LINEAGE_DIR.
//
// The processes of one instance take turns (G4) under a Postgres
// session advisory lock, which every pod already reaches; without it two
// pods finding one restored database would both make new epochs, where
// the folder's flock makes one. The lock is no part of the value: a
// restore of the database cannot bring it back, and losing it with a
// connection only ends a turn.
type kubeOutside struct {
	api  *kube.Client
	name string
	pool *pgxpool.Pool
}

// KubeOutside is the ConfigMap name in api's namespace, with turns taken
// under an advisory lock of pool's database.
func KubeOutside(api *kube.Client, name string, pool *pgxpool.Pool) Outside {
	return &kubeOutside{api: api, name: name, pool: pool}
}

// guardLockClass and guardLockKey are the advisory lock's two keys: a
// class of its own ("Line"), so it shares no key space with Hearth's
// other advisory locks (internal/files/section).
const (
	guardLockClass int32 = 0x4c696e65
	guardLockKey   int32 = 1
)

// The ConfigMap's keys and the labels it is made with.
const (
	keyCurrent = "current"
	keyNext    = "next"
)

var guardLabels = map[string]string{
	"app.kubernetes.io/name":      "hearth",
	"app.kubernetes.io/component": "sync-restore-guard",
	// Never in a Velero backup, so never brought back by its restore.
	"velero.io/exclude-from-backup": "true",
}

func (k *kubeOutside) Where() string {
	return "ConfigMap " + k.api.Namespace() + "/" + k.name
}

// Lock takes the advisory lock on a connection of its own, held until
// unlock. A connection whose unlock fails is closed, which ends the lock
// with it, rather than going back to the pool still holding it.
func (k *kubeOutside) Lock(ctx context.Context) (func(), error) {
	conn, err := k.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("sync: restore guard lock: %w", err)
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1, $2)", guardLockClass, guardLockKey); err != nil {
		conn.Release()
		return nil, fmt.Errorf("sync: restore guard lock: %w", err)
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), unlockTimeout)
		defer cancel()
		if _, err := conn.Exec(ctx, "SELECT pg_advisory_unlock($1, $2)", guardLockClass, guardLockKey); err != nil {
			// Closing the connection ends its session, and the lock
			// with it.
			closing, stop := context.WithTimeout(context.WithoutCancel(ctx), unlockTimeout)
			_ = conn.Conn().Close(closing)
			stop()
		}
		conn.Release()
	}, nil
}

// unlockTimeout bounds the unlock: a database that does not answer must
// not hold the check (and RunLineage's loop) for good; the connection is
// closed instead, which frees the lock as surely.
var unlockTimeout = 3 * time.Second

// Read reads the ConfigMap. None at all is no value (version "": the
// next write makes it); any other failure, a refusal of the service
// account included, is an error naming the object.
func (k *kubeOutside) Read(ctx context.Context) (outside, string, bool, error) {
	cm, err := k.api.GetConfigMap(ctx, k.name)
	if errors.Is(err, kube.ErrNotFound) {
		return outside{}, "", false, nil
	}
	if err != nil {
		return outside{}, "", false, k.failed(err)
	}
	v := outside{Current: cm.Data[keyCurrent], Next: cm.Data[keyNext]}
	return v, cm.Metadata.ResourceVersion, v.Current != "" || v.Next != "", nil
}

// Write makes the ConfigMap when the check found none (version ""), and
// otherwise patches it at version. A conflict, or the object deleted
// since it was read, is errOutsideMoved.
func (k *kubeOutside) Write(ctx context.Context, v outside, version string) (string, error) {
	var cm *kube.ConfigMap
	var err error
	if version == "" {
		data := map[string]string{keyCurrent: v.Current}
		if v.Next != "" {
			data[keyNext] = v.Next
		}
		cm, err = k.api.CreateConfigMap(ctx, &kube.ConfigMap{Metadata: kube.Meta{Name: k.name, Labels: guardLabels,
			Annotations: map[string]string{"hearth/purpose": "the sync restore guard's outside value (docs/sync-api.md 6.8): never back it up, never restore it"}},
			Data: data})
	} else {
		var next *string
		if v.Next != "" {
			next = &v.Next
		}
		cm, err = k.api.PatchConfigMapData(ctx, k.name, version, map[string]*string{keyCurrent: &v.Current, keyNext: next})
	}
	switch {
	case errors.Is(err, kube.ErrConflict), errors.Is(err, kube.ErrNotFound):
		return "", errOutsideMoved
	case err != nil:
		return "", k.failed(err)
	}
	return cm.Metadata.ResourceVersion, nil
}

// failed names the object and what to look at.
func (k *kubeOutside) failed(err error) error {
	return fmt.Errorf("sync: restore guard %s (SYNC_RESTORE_GUARD_CONFIGMAP; the pod's service account needs get, create and patch on it): %w", k.Where(), err)
}

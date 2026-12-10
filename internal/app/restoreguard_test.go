package app

import (
	"strings"
	"testing"

	"hearth/internal/config"
)

// TestRestoreGuardOutsideAPod: SYNC_RESTORE_GUARD=kubernetes in a process
// that is not in a pod stops the start with the reason, never a quiet
// folder in its place; folder gives the folder.
func TestRestoreGuardOutsideAPod(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	_, err := restoreGuard(config.Files{SyncRestoreGuard: config.RestoreGuardKubernetes, SyncRestoreGuardConfigMap: "hearth-sync-guard"}, nil)
	if err == nil || !strings.Contains(err.Error(), "SYNC_RESTORE_GUARD=kubernetes") || !strings.Contains(err.Error(), "not running in a Kubernetes pod") {
		t.Fatalf("kubernetes outside a pod: %v", err)
	}
	dir := t.TempDir()
	o, err := restoreGuard(config.Files{SyncRestoreGuard: config.RestoreGuardFolder, SyncLineageDir: dir}, nil)
	if err != nil || !strings.HasPrefix(o.Where(), dir) {
		t.Fatalf("folder: %v, %v", o, err)
	}
	if _, err := restoreGuard(config.Files{}, nil); err == nil {
		t.Fatal("no place named: no error")
	}
}

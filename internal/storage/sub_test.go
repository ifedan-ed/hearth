package storage_test

import (
	"testing"

	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/storage/storagetest"
)

// A Sub passes the same contract as any backend.
func TestSubContract(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Backend {
		b, err := local.New(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return storage.NewSub(b, "users/7/files")
	})
}

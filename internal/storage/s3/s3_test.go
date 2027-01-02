package s3

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"github.com/minio/minio-go/v7"

	"hearth/internal/storage"
	"hearth/internal/storage/storagetest"
)

// testConfig reads the throwaway store from the environment
// (scripts/test-storage.sh, or CI's S3 service, Silo). Each call gets a fresh
// random prefix, so subtests never see each other's objects.
func testConfig(t *testing.T) Config {
	endpoint := os.Getenv("TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("TEST_S3_ENDPOINT not set: run scripts/test.sh (S3 tests need a real S3 server)")
	}
	var buf [6]byte
	rand.Read(buf[:])
	return Config{
		Endpoint:  endpoint,
		Bucket:    os.Getenv("TEST_S3_BUCKET"),
		AccessKey: os.Getenv("TEST_S3_ACCESS_KEY"),
		SecretKey: os.Getenv("TEST_S3_SECRET_KEY"),
		Prefix:    "test-" + hex.EncodeToString(buf[:]),
		PathStyle: true,
	}
}

// newBackend makes the bucket if needed and removes the prefix's objects
// after the subtest.
func newBackend(t *testing.T) storage.Backend {
	cfg := testConfig(t)
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ok, err := b.Client().BucketExists(ctx, cfg.Bucket)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		if err := b.Client().MakeBucket(ctx, cfg.Bucket, minio.MakeBucketOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		objs, err := b.objectsUnder(ctx, "")
		if err != nil {
			t.Errorf("cleanup list: %v", err)
			return
		}
		keys := make([]string, len(objs))
		for i, o := range objs {
			keys[i] = o.Key
		}
		if err := b.removeKeys(ctx, keys); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	return b
}

// TestContract runs the shared storage contract against a real S3 server (Silo).
func TestContract(t *testing.T) { storagetest.Run(t, newBackend) }

// TestCheck: the readiness check sees a missing bucket.
func TestCheck(t *testing.T) {
	cfg := testConfig(t)
	newBackend(t) // makes the bucket
	b, _ := New(cfg)
	if err := b.Check(context.Background()); err != nil {
		t.Fatalf("Check on the test bucket: %v", err)
	}
	cfg.Bucket = "no-such-bucket-hearth"
	b, _ = New(cfg)
	if err := b.Check(context.Background()); err == nil {
		t.Fatal("Check on a missing bucket passed")
	}
}

// TestPrefixIsolation: two stores in one bucket under different prefixes
// do not see each other.
func TestPrefixIsolation(t *testing.T) {
	a, b := newBackend(t), newBackend(t)
	ctx := context.Background()
	if err := a.MakeDir(ctx, "only-in-a"); err != nil {
		t.Fatal(err)
	}
	if list, err := b.List(ctx, ""); err != nil || len(list) != 0 {
		t.Fatalf("other prefix lists %+v, %v", list, err)
	}
}

// TestLeavesOut: a folder says so when a key under it is no path here.
func TestLeavesOut(t *testing.T) {
	b := newBackend(t).(*Backend)
	ctx := context.Background()
	if err := b.MakeDir(ctx, "f/sub"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write(ctx, "f/sub/a", strings.NewReader("a"), 1); err != nil {
		t.Fatal(err)
	}
	if out, err := b.LeavesOut(ctx, "f"); err != nil || out {
		t.Fatalf("a folder that is listed whole: %v %v", out, err)
	}
	if _, err := b.c.PutObject(ctx, b.bucket, b.key(`f/sub/b\c`), strings.NewReader("b"), 1, minio.PutObjectOptions{}); err != nil {
		t.Fatal(err)
	}
	if out, err := b.LeavesOut(ctx, "f"); err != nil || !out {
		t.Fatalf("a folder with a key that is no path: %v %v", out, err)
	}
}

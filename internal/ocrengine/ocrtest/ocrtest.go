// Package ocrtest gives tests the text recognition helper the test
// environment names (scripts/test.sh sets TEST_OCR_HELPER and
// TEST_OCR_MODELS when scripts/build-ocr-helper.sh has built ocr/bin),
// confined as on the server, or skips the test without it.
package ocrtest

import (
	"os"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/ocrengine"
)

// Paths are the helper and its models, or "" when the environment has
// none.
func Paths() (helper, models string) {
	return os.Getenv("TEST_OCR_HELPER"), os.Getenv("TEST_OCR_MODELS")
}

// Engine is the helper as the server runs it (two readings at once, 2 GB
// each), with no load to choose tiny by; the test is skipped without it.
func Engine(t testing.TB) *ocrengine.Engine {
	t.Helper()
	helper, models := Paths()
	if helper == "" || models == "" {
		t.Skip("TEST_OCR_HELPER and TEST_OCR_MODELS not set (scripts/build-ocr-helper.sh)")
	}
	e, err := ocrengine.New(ocrengine.Config{Path: helper, ModelsDir: models, Limiter: jailtest.Program(t), Workers: 2, Threads: 2,
		Timeout: 3 * time.Minute, MemoryMB: 2048, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

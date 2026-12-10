package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"hearth/internal/fault"
)

// TestSyncBatchRefusalCarriesRetryAfter: an item refused with a time to
// wait (a 429, a 503 naming a mount) gives that time as `retryAfter`,
// the seconds its own answer's Retry-After would say (22.2; review of
// 2026-12-10, S1); a refusal without one has none.
func TestSyncBatchRefusalCarriesRetryAfter(t *testing.T) {
	s := &Server{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx := context.Background()
	waited := s.refusalResult(ctx, fault.TooMany(90*time.Second))
	if waited.Status != 429 || waited.Code != "throttled" || waited.RetryAfter != 90 {
		t.Fatalf("a 429 with a wait: %+v", waited)
	}
	plain := s.refusalResult(ctx, fault.New(409, "exists", "taken"))
	if plain.RetryAfter != 0 {
		t.Fatalf("a refusal without a wait: %+v", plain)
	}
	b, err := json.Marshal(plain)
	if err != nil || strings.Contains(string(b), "retryAfter") {
		t.Fatalf("retryAfter written without a wait: %s %v", b, err)
	}
}

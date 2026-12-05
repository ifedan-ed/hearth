package stopping

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"hearth/internal/config"
)

// The totals the deployments are sized for (deploy/docker-compose.yml,
// the chart): a change here is a change there.
func TestAfterGracePerRole(t *testing.T) {
	for role, want := range map[config.Role]time.Duration{
		config.RoleWeb: 28 * time.Second, config.RoleJobs: 26 * time.Second, config.RoleAll: 36 * time.Second,
	} {
		if got := AfterGrace(role); got != want {
			t.Errorf("%s: %v, want %v", role, got, want)
		}
	}
	if got := ShortestAfterGrace(); got != 26*time.Second {
		t.Errorf("shortest: %v", got)
	}
}

// budget.json is what tools outside Go read; it must say what the code
// does. UPDATE_STOP_BUDGET=1 writes it anew.
func TestBudgetFileCurrent(t *testing.T) {
	want := JSON()
	if os.Getenv("UPDATE_STOP_BUDGET") != "" {
		if err := os.WriteFile("budget.json", want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile("budget.json")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("internal/stopping/budget.json is not current (UPDATE_STOP_BUDGET=1 go test ./internal/stopping): %v\n%s", err, want)
	}
}

// Wait waits only for the role's own steps, returns as soon as each is
// done, and never longer than a step's bound.
func TestWaitTakesTheRolesStepsOnly(t *testing.T) {
	closed := make(chan struct{})
	close(closed)
	var done Done
	for i := range done {
		done[i] = closed
	}
	done[JobsReleased] = nil // web never waits for it: a nil channel would block
	start := time.Now()
	Wait(context.Background(), slog.New(slog.DiscardHandler), config.RoleWeb, done)
	if d := time.Since(start); d > time.Second {
		t.Fatalf("web waited %v for steps that were done", d)
	}
}

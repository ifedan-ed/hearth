package main

import (
	"testing"

	"hearth/internal/stopping"
)

// TestConnLingerWithinStopBudget: the wait for slow readers runs beside
// the stop's own steps, so it costs the stop nothing only while it is no
// longer than the shortest role's steps; a longer one would outlast the
// stop timeouts worked out from internal/stopping (budget.json).
func TestConnLingerWithinStopBudget(t *testing.T) {
	if short := stopping.ShortestAfterGrace(); connLinger > short {
		t.Fatalf("connLinger %v is longer than the shortest role's stop steps (%v): the stop timeouts no longer cover it", connLinger, short)
	}
}

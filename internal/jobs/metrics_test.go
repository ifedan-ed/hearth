package jobs_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

// The lanes' figures for Prometheus: three jobs of a lane due a minute
// ago and one due tomorrow give due 3, pending 4 and a lag of about a
// minute; a lane with nothing shows zeros, not nothing.
func TestLaneMetrics(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	r := jobs.New(pool, slog.Default(), 1)
	r.AddLane(jobs.Lane{Name: "imaging", Width: 1})
	r.AddLane(jobs.Lane{Name: "quiet", Width: 1})
	r.Register(jobs.Kind{Name: "test.picture", Lane: "imaging", Handler: func(context.Context, json.RawMessage) error { return nil }})
	for i := range 3 {
		if _, err := r.EnqueueAt(ctx, "test.picture", strconv.Itoa(i), nil, time.Now().Add(-time.Minute), jobs.PriorityBulk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.EnqueueAt(ctx, "test.picture", "later", nil, time.Now().Add(24*time.Hour), jobs.PriorityBulk); err != nil {
		t.Fatal(err)
	}
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(r.LaneCollectorForTest())
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, f := range families {
		for _, m := range f.GetMetric() {
			key := f.GetName()
			for _, l := range m.GetLabel() {
				key += " " + l.GetValue()
			}
			got[key] = m.GetGauge().GetValue()
		}
	}
	if got["hearth_job_lane_due imaging"] != 3 || got["hearth_job_lane_jobs imaging pending"] != 4 {
		t.Fatalf("imaging: %v", got)
	}
	if lag := got["hearth_job_lane_oldest_due_seconds imaging"]; lag < 55 || lag > 120 {
		t.Fatalf("lag %v s, want about 60", lag)
	}
	if v, ok := got["hearth_job_lane_due quiet"]; !ok || v != 0 {
		t.Fatalf("quiet lane: %v", got)
	}
	if _, ok := got["hearth_job_lane_due timed"]; !ok {
		t.Fatalf("no timed figure: %v", got)
	}
}

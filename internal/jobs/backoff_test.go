package jobs_test

import (
	"testing"
	"time"

	"hearth/internal/jobs"
)

// TestBackoffAtEveryAttempt: the wait before a retry is 5 s doubling up
// to an hour, plus at most a fifth, at any attempt number. A job retried
// for days reaches attempts where the doubling no longer fits a Duration;
// there the wait was negative and its jitter a panic that took the jobs
// process down.
func TestBackoffAtEveryAttempt(t *testing.T) {
	for attempt := int32(-1); attempt <= 5000; attempt++ {
		want := time.Hour
		if attempt <= 10 {
			want = 5 * time.Second
			for i := int32(1); i < attempt; i++ {
				want *= 2
			}
		}
		for range 20 {
			got := jobs.BackoffForTest(attempt)
			if got < want || got > want+want/5 {
				t.Fatalf("attempt %d: a wait of %s, want %s to %s", attempt, got, want, want+want/5)
			}
		}
	}
	if got := jobs.BackoffForTest(1 << 30); got < time.Hour || got > time.Hour+12*time.Minute {
		t.Fatalf("attempt 2^30: a wait of %s", got)
	}
}

// A mail is tried for about a day before it is given up.
func TestMailIsTriedForADay(t *testing.T) {
	var all time.Duration
	for attempt := int32(1); attempt < jobs.MailAttempts; attempt++ {
		all += jobs.BackoffForTest(attempt)
	}
	if all < 23*time.Hour || all > 30*time.Hour {
		t.Fatalf("given up after %s", all)
	}
}

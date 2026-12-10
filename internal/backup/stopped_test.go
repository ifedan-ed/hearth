package backup

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A run or test whose job the server stopped (its context cancelled, as a
// deploy does) is recorded as stopped and handed on; one that timed out
// or failed stays a failure.
func TestStoppedByRestart(t *testing.T) {
	boom := errors.New("restic: exit 1")
	if err := stopped(context.Background(), boom); err != boom {
		t.Fatalf("a failure: %v", err)
	}
	if err := stopped(context.Background(), nil); err != nil {
		t.Fatalf("a run that ended well: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := stopped(ctx, context.Canceled); !errors.Is(err, errStopped) {
		t.Fatalf("stopped by a restart: %v", err)
	}
	if err := stopped(ctx, nil); err != nil {
		t.Fatalf("done just as the server stopped: %v", err)
	}
	late, cancel2 := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel2()
	<-late.Done()
	if err := stopped(late, context.DeadlineExceeded); errors.Is(err, errStopped) {
		t.Fatal("a run past its timeout is a failure, not a restart")
	}
}

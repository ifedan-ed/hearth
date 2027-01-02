package httpapi

import "time"

// SetSyncBatchStall shortens how long a batch may send nothing, and gives
// back what puts it right.
func SetSyncBatchStall(d time.Duration) (restore func()) {
	was := syncBatchStall
	syncBatchStall = d
	return func() { syncBatchStall = was }
}

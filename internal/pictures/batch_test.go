package pictures

import (
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"hearth/internal/files"
	"hearth/internal/testenv"
)

// A batch whose job failed for good ends on screen: what was done stays
// done, and the pictures it did not come to have failed.
func TestBatchFailedEnds(t *testing.T) {
	s := New(Deps{KV: testenv.Valkey(t), Log: slog.New(slog.DiscardHandler)})
	u := files.User{ID: 7}
	st := stored{Owner: u.ID, BatchState: BatchState{ID: "test-failed-batch", Total: 3, Done: 1, Items: []BatchItem{{File: 1, Done: true}, {File: 2}, {File: 3}}}}
	if err := s.save(t.Context(), &st); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(batchPayload{ID: st.ID, User: u})
	if err != nil {
		t.Fatal(err)
	}
	s.BatchJob().OnFail(t.Context(), raw, errors.New("the time is up"))
	got, err := s.Batch(t.Context(), u, st.ID)
	if err != nil || !got.Finished || got.Done != 1 || got.Failed != 2 || got.Items[0].Error != "" || got.Items[1].Error == "" || got.Items[2].Error == "" {
		t.Fatalf("%+v, %v", got, err)
	}
}

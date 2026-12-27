package talk_test

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"hearth/internal/talk"
)

// TestSealingNumber holds the sealing number to the vectors the web client
// has too.
func TestSealingNumber(t *testing.T) {
	raw, err := os.ReadFile("../../crypt/vectors/talk_sealing.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Host, Number string
		Room         int64
	}
	if err := json.Unmarshal(raw, &vectors); err != nil || len(vectors) == 0 {
		t.Fatal(err)
	}
	for _, v := range vectors {
		n := talk.SealingNumber(v.Host, v.Room)
		if strconv.FormatInt(n, 10) != v.Number || n < 1<<52 || n >= 1<<53 {
			t.Errorf("%s %d: %d, not %s", v.Host, v.Room, n, v.Number)
		}
	}
}

package meetrec

import (
	"errors"
	"io"
	"strings"
	"testing"
)

// TestCappedRecording fails a body that runs past its limit and passes
// one that ends on it.
func TestCappedRecording(t *testing.T) {
	read := func(body string) error {
		_, err := io.ReadAll(&capped{ReadCloser: io.NopCloser(strings.NewReader(body)), left: 4})
		return err
	}
	if err := read("four"); err != nil {
		t.Fatal(err)
	}
	if err := read("fives"); !errors.Is(err, errTooLarge) {
		t.Fatal("an oversized recording was accepted", err)
	}
}

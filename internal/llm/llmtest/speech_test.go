package llmtest

import "testing"

// TestSilenceIsWAV: the stand-in's audio is a whole WAV file a browser
// plays (RIFF, a 16-byte fmt chunk, the data's length right).
func TestSilenceIsWAV(t *testing.T) {
	b := Silence(500)
	if string(b[0:4]) != "RIFF" || string(b[8:16]) != "WAVEfmt " || b[16] != 16 || string(b[36:40]) != "data" || len(b) != 44+8000 {
		t.Fatalf("not a WAV file: % x", b[:44])
	}
}

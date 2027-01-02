package app

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/files"
	"hearth/internal/meetrec"
)

// A recording's name is one Files takes, with room for " (2)", whatever
// script the meeting's title is written in.
func TestRecordingNameFits(t *testing.T) {
	at := time.Date(2026, 12, 22, 14, 5, 0, 0, time.UTC)
	for _, title := range []string{strings.Repeat("a", 200), strings.Repeat("会", 200), strings.Repeat("क", 77), strings.Repeat("🎉", 200), "Check in"} {
		name := recordingName(meetrec.Kept{Title: title, RecordedAt: at}, time.UTC)
		if !files.ValidName(strings.TrimSuffix(name, ".mp4")+" (2).mp4") || !strings.HasSuffix(name, " 2026-12-22 14.05.mp4") || !strings.HasPrefix(name, title[:6]) {
			t.Errorf("%d bytes: %q", len(name), name)
		}
	}
}

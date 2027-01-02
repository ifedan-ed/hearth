package doc

import (
	"testing"
	"time"
)

// The times of creation other programs write are read.
func TestReadCreated(t *testing.T) {
	day := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	at := day.Add(15*time.Hour + 4*time.Minute)
	for v, want := range map[string]time.Time{
		"2026-01-02T15:04:05Z":      at.Add(5 * time.Second),
		"2026-01-02T16:04:05+01:00": at.Add(5 * time.Second),
		"2026-01-02 15:04:05Z":      at.Add(5 * time.Second),
		"2026-01-02 15:04:05":       at.Add(5 * time.Second),
		"2026-01-02T15:04:05":       at.Add(5 * time.Second),
		`"2026-01-02 15:04"`:        at,
		"2026-01-02T15:04":          at,
		"2026-01-02":                day,
		"last winter":               {},
	} {
		m, _ := SplitMeta([]byte("---\ncreated: " + v + "\n---\nA\n"))
		if !m.Created.Equal(want) || !m.HasCreated() {
			t.Errorf("%s: %v (%v)", v, m.Created, m.HasCreated())
		}
	}
	if m, _ := SplitMeta([]byte("---\naliases: [created]\n---\nA\n")); m.HasCreated() {
		t.Error("a file that does not say when it was made")
	}
}

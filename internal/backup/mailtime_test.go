package backup

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/config"
)

// When the mail is due: with Hearth's backup, only while that is on; at a
// time of its own, whatever Hearth's own does.
func TestMailTime(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	s := New(Deps{Config: config.Backup{Restic: "restic"}, MailPool: &pgxpool.Pool{}, Now: func() time.Time { return now }})
	at := func(h, m int) time.Time { return time.Date(2026, 12, 26, h, m, 0, 0, time.UTC) }
	hearth := Plan{Kind: "local", Schedule: true, Hour: 2, Minute: 30}
	off := Plan{Kind: "local", Hour: 2, Minute: 30}
	for _, c := range []struct {
		name string
		set  Plan
		mail MailPlan
		want time.Time
		on   bool
	}{
		{"with Hearth's", hearth, MailPlan{On: true, Hour: 5}, at(2, 30), true},
		{"with Hearth's, which is off", off, MailPlan{On: true}, at(2, 30), false},
		{"apart, Hearth's on", hearth, MailPlan{On: true, Apart: true, Hour: 5, Minute: 15}, at(5, 15), true},
		{"apart, Hearth's off", off, MailPlan{On: true, Apart: true, Hour: 5, Minute: 15}, at(5, 15), true},
		{"off", hearth, MailPlan{Apart: true, Hour: 5}, time.Time{}, false},
		{"no place to back up to", Plan{Schedule: true}, MailPlan{On: true, Apart: true}, time.Time{}, false},
	} {
		if got, on := s.mailTime(c.set, c.mail); on != c.on || on && !got.Equal(c.want) {
			t.Errorf("%s: %v %v, want %v %v", c.name, got, on, c.want, c.on)
		}
	}
	if _, on := New(Deps{Config: config.Backup{Restic: "restic"}}).mailTime(hearth, MailPlan{On: true}); on {
		t.Error("due without the mail database's address")
	}
}

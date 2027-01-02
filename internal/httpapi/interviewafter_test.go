package httpapi_test

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"hearth/internal/interviews"
	"hearth/internal/mail"
)

// closing is the page that asked for a change being closed once the change is
// stored: at the first step after it, its request is over.
type closing struct {
	interviews.Calls
	interviews.Jobs
	close func()
	// did are the steps that were still done, each with what stopped it.
	did []string
}

func (c *closing) step(ctx context.Context, what string) error {
	c.close()
	c.did = append(c.did, fmt.Sprint(what, " ", ctx.Err()))
	return ctx.Err()
}

func (c *closing) EndMeetingOf(ctx context.Context, owner int64, token string) error {
	if err := c.step(ctx, "ended"); err != nil {
		return err
	}
	return c.Calls.EndMeetingOf(ctx, owner, token)
}

func (c *closing) Enqueue(ctx context.Context, _, _ string, _ any, _ time.Time) (int64, error) {
	return 1, c.step(ctx, "mailed")
}

type mailOn struct{}

func (mailOn) Enabled() bool                            { return true }
func (mailOn) Send(context.Context, mail.Message) error { return nil }

// TestInterviewPageClosed: what follows a stored change is done though the
// page that asked for it is closed: the call ends, the applicant is told and
// their application goes to the trash.
func TestInterviewPageClosed(t *testing.T) {
	for name, c := range map[string]struct {
		change func(ctx context.Context, s *interviews.Service, owner, season, day, listed, person int64) error
		did    []string
	}{
		"a day deleted": {func(ctx context.Context, s *interviews.Service, owner, _, day, _, _ int64) error {
			return s.Delete(ctx, owner, "alex", day)
		}, []string{"ended <nil>", "mailed <nil>"}},
		"an applicant taken off the day": {func(ctx context.Context, s *interviews.Service, owner, _, day, _, person int64) error {
			_, err := s.DeleteApplicant(ctx, owner, day, person)
			return err
		}, []string{"ended <nil>", "mailed <nil>"}},
		"an applicant taken off the list": {func(ctx context.Context, s *interviews.Service, owner, season, _, listed, _ int64) error {
			_, err := s.DeleteListed(ctx, owner, season, listed)
			return err
		}, []string{"ended <nil>"}},
	} {
		t.Run(name, func(t *testing.T) {
			e, _ := callsEnv(t)
			alex := newTalker(t, e, "alex")
			now := func() time.Time { return time.Date(2032, 1, 2, 12, 0, 0, 0, time.UTC) }
			e.app.Interviews.SetClock(now)
			s := newInterviewSeason(t, alex.client)
			day := s.day("2032-01-14")
			day.do("POST", "/applicants", people("Amara Osei"))
			amara := day.named("Amara")
			day.do("PUT", fmt.Sprintf("/applicants/%.0f/application", amara["id"]), []byte(applicationPDF+"Amara"))
			day.do("POST", "/timetable", nil)
			p := day.d["places"].([]any)[0].(map[string]any)
			day.do("POST", fmt.Sprintf("/items/r%.0f-%.0f/join", p["room"], p["round"]), nil)
			if _, err := e.app.Pool.Exec(t.Context(), `UPDATE interview_applicants SET invited_at = now()`); err != nil {
				t.Fatal(err)
			}
			s.do("GET", "", nil)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			after := &closing{Calls: e.app.Talk, close: cancel}
			sv := interviews.New(interviews.Deps{Pool: e.app.Pool, Calls: after, Files: e.app.Files, Mailer: mailOn{}, Jobs: after,
				Log: slog.Default(), Origin: e.base, MasterKey: e.cfg.MasterKey, Now: now})
			err := c.change(ctx, sv, alex.p.User, num(t, s.d, "id"), num(t, day.d, "id"), num(t, s.one("Amara"), "id"), num(t, amara, "id"))
			if err != nil && ctx.Err() == nil {
				t.Fatal(err)
			}
			if fmt.Sprint(after.did) != fmt.Sprint(c.did) {
				t.Errorf("done after the change: %v, want %v", after.did, c.did)
			}
			var open int
			if err := e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM talk_meetings WHERE interview AND ended_at IS NULL`).Scan(&open); err != nil || open != 0 {
				t.Errorf("%d calls left open, %v", open, err)
			}
			var files int
			if err := e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM interview_people WHERE file_id IS NOT NULL`).Scan(&files); err != nil || files != 0 {
				t.Errorf("%d applications still named, %v", files, err)
			}
			if c := must(t, alex.do("GET", "/api/v1/files/list?path=/Interviews/Interviews%202032-01-14", nil), 200).body["children"].([]any); len(c) != 0 {
				t.Errorf("the application was left in Files: %v", c)
			}
		})
	}
}

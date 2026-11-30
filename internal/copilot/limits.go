package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"hearth/internal/copilot/tool"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// A deployment's limits (Maintainer, 2026-11-24: "no limits now; limits are
// per deployment"): its admins may cap how often each person calls a
// tool in a day (Administration, Copilot). Hearth sets none itself: the
// setting starts empty, and an empty setting means no limit, said in
// words on the screen. One kind of limit serves every tool, present and
// later (a picture model's calls per day is the same setting as a
// search's), so no step adds a limit of its own.

// LimitQuestions is the limit, among the tools' ones, on how many
// questions (sends and regenerated answers) a person may ask in a day.
const LimitQuestions = "questions"

// maxLimit bounds what an admin may enter, so a typing slip is refused
// rather than taken as "unlimited".
const maxLimit = 100_000

var errLimit = fault.Invalid("bad_limit", fmt.Sprintf("A limit is a whole number from 1 to %d, for a tool there is", maxLimit))

// limitsOf reads the settings row's limits.
func limitsOf(row store.AiSetting) (map[string]int, error) {
	limits := map[string]int{}
	if len(row.ToolLimits) == 0 {
		return limits, nil
	}
	if err := json.Unmarshal(row.ToolLimits, &limits); err != nil {
		return nil, fmt.Errorf("copilot: tool limits: %w", err)
	}
	return limits, nil
}

// toolList is every tool, as the admins' screen lists it: load_tools is
// left out, as it only names other tools (nothing to limit).
func (s *Service) toolList() []ToolInfo {
	var out []ToolInfo
	for _, t := range s.tools.All() {
		if t.Name == tool.LoadTools {
			continue
		}
		out = append(out, ToolInfo{Name: t.Name, Title: t.Title, Group: s.tools.Group(t.Name), Kind: t.Kind.String()})
	}
	return out
}

// SetLimits replaces the deployment's limits: calls per person per day,
// by tool name. A tool left out has no limit; an empty map removes them
// all.
func (s *Service) SetLimits(ctx context.Context, limits map[string]int) (CopilotAdminView, error) {
	for name, n := range limits {
		if _, ok := s.tools.Get(name); (!ok && name != LimitQuestions) || name == tool.LoadTools || n < 1 || n > maxLimit {
			return CopilotAdminView{}, errLimit
		}
	}
	if limits == nil {
		limits = map[string]int{}
	}
	raw, err := json.Marshal(limits)
	if err != nil {
		return CopilotAdminView{}, err
	}
	if _, err := s.settings(ctx); err != nil {
		return CopilotAdminView{}, err
	}
	if err := s.q.SetCopilotToolLimits(ctx, raw); err != nil {
		return CopilotAdminView{}, err
	}
	return s.AdminSettings(ctx)
}

// allowMessage counts a question against the deployment's daily limit on
// questions, when it has one (no statement otherwise).
func (s *Service) allowMessage(ctx context.Context, p tool.Person, lim tool.Limiter) error {
	if lim == nil {
		return nil
	}
	return lim.Allow(ctx, p, LimitQuestions)
}

// limiter is a turn's tool.Limiter: nil when the deployment has no
// limits, so the runner then asks nothing.
func (s *Service) limiter(limits map[string]int) tool.Limiter {
	if len(limits) == 0 {
		return nil
	}
	return &dayLimits{q: s.q, limits: maps.Clone(limits), now: s.now}
}

// dayLimits counts the calls of limited tools per person and day (their
// own day, in their time zone), in copilot_tool_usage.
type dayLimits struct {
	q      *store.Queries
	limits map[string]int
	now    func() time.Time
}

// Allow counts one call, or refuses it once the day's limit is reached.
// A tool without a limit costs nothing.
func (d *dayLimits) Allow(ctx context.Context, p tool.Person, name string) error {
	limit, ok := d.limits[name]
	if !ok {
		return nil
	}
	day := d.now().In(p.Location())
	_, err := d.q.UseCopilotTool(ctx, store.UseCopilotToolParams{UserID: p.ID, Tool: name,
		Day: pgtype.Date{Time: time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC), Valid: true}, Lim: int32(limit)})
	if errors.Is(err, pgx.ErrNoRows) {
		if name == LimitQuestions {
			return fault.New(429, "question_limit", fmt.Sprintf("This server allows %d questions a day per person, and today's are used", limit))
		}
		return fault.New(429, "tool_limit", fmt.Sprintf("this server allows %d of these a day per person, and today's are used", limit))
	}
	return err
}

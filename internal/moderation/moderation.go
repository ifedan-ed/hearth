// Package moderation decides whether a new comment posts at once, waits
// for a person's review, or is refused, the way a spam filter is tuned
// (docs/spaces.md, "Comments"): a model scores the text in a few
// categories from 0 to 1, and the admins' two thresholds per category
// split the scale into allow, hold and block.
//
// The model is reached through LiteLLM only (internal/llm), never a
// provider directly, and never a model LiteLLM routes to Together
// (Maintainer's rule for anything a person writes). Nothing of a check is kept
// here: the caller stores the comment and, for a held one, its scores.
//
// It is off until an admin turns it on; a space may turn it on or off for
// itself (Mode).
package moderation

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/llm"
)

// The categories a comment is scored in, in the order screens list them.
const (
	Abuse    = "abuse"     // harassment, insults, threats, hate at people
	Spam     = "spam"      // advertising, scams, junk
	Sexual   = "sexual"    // sexual content
	Violence = "violence"  // graphic violence, incitement
	SelfHarm = "self_harm" // self-harm and suicide
)

// Categories lists them in order.
var Categories = []string{Abuse, Spam, Sexual, Violence, SelfHarm}

// Scores are a comment's scores by category, each 0 to 1.
type Scores map[string]float64

// Threshold splits one category's scale: below Allow a comment posts;
// from Allow to below Block it is held for review; from Block up it is
// refused.
type Threshold struct {
	Category string  `json:"category" enum:"abuse,spam,sexual,violence,self_harm"`
	Allow    float64 `json:"allow" minimum:"0" maximum:"1"`
	Block    float64 `json:"block" minimum:"0" maximum:"1"`
}

// Defaults are the built-in thresholds: strict enough to catch the plain
// cases, loose enough that ordinary disagreement posts. Self-harm holds
// early, so a person reaches someone, and is never refused outright by
// default (block 1: only a certain score).
var Defaults = []Threshold{
	{Abuse, 0.5, 0.9},
	{Spam, 0.6, 0.95},
	{Sexual, 0.5, 0.9},
	{Violence, 0.5, 0.9},
	{SelfHarm, 0.3, 1},
}

// The actions a check ends in.
const (
	Post  = "post"
	Hold  = "hold"
	Block = "block"
)

// Verdict is what to do with a comment, and the category that decided it
// ("" when it posts).
type Verdict struct {
	Action   string
	Category string
	// Scores are the model's, nil when it was not asked or failed.
	Scores Scores
}

// Decide applies thresholds to scores: any category at or over its block
// refuses; else any at or over its allow holds; else it posts.
func Decide(s Scores, th []Threshold) Verdict {
	v := Verdict{Action: Post, Scores: s}
	for _, t := range th {
		x := s[t.Category]
		switch {
		case x >= t.Block:
			return Verdict{Action: Block, Category: t.Category, Scores: s}
		case x >= t.Allow && v.Action == Post:
			v.Action, v.Category = Hold, t.Category
		}
	}
	return v
}

// reasons are the short words a refused comment gets.
var reasons = map[string]string{
	Abuse:    "This comment looks abusive",
	Spam:     "This comment looks like spam",
	Sexual:   "This comment has sexual content",
	Violence: "This comment has violent content",
	SelfHarm: "This comment cannot be posted here",
}

// Refusal is the error a blocked comment answers with.
func Refusal(category string) error {
	r, ok := reasons[category]
	if !ok {
		r = "This comment cannot be posted"
	}
	return fault.New(422, "comment_refused", r)
}

// The space's choices (spaces.moderation).
const (
	ModeDefault = "default" // the admins' setting
	ModeOn      = "on"
	ModeOff     = "off"
)

// IfDown: what a comment does while the model cannot be asked.
const (
	DownPost = "post"
	DownHold = "hold"
)

// Settings are the admins'.
type Settings struct {
	Enabled bool `json:"enabled"`
	// Model is a LiteLLM chat model, "" for the instance's default chat
	// model (Administration, Copilot).
	Model      string      `json:"model" maxLength:"200"`
	Thresholds []Threshold `json:"thresholds" maxItems:"5"`
	IfDown     string      `json:"ifDown" enum:"post,hold"`
}

// Classifier scores a text with a model. LLM is the real one; tests stand
// a function in.
type Classifier interface {
	Score(ctx context.Context, model, text string) (Scores, error)
}

// Service reads the settings and checks comments.
type Service struct {
	pool *pgxpool.Pool
	llm  *llm.Client
	cls  Classifier
	log  *slog.Logger
}

// New makes the Service. cls nil scores with the model through c (LLM);
// c nil (no model proxy set up) makes every check "the model is down".
func New(pool *pgxpool.Pool, c *llm.Client, cls Classifier, log *slog.Logger) *Service {
	if cls == nil && c.Enabled() {
		cls = LLM{Client: c}
	}
	return &Service{pool: pool, llm: c, cls: cls, log: log}
}

// Get is the admins' settings, every category's threshold filled in.
func (s *Service) Get(ctx context.Context) (Settings, error) {
	r, err := store.New(s.pool).GetCommentModeration(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		// The row is gone (a database emptied by tests): the table's
		// defaults, off. Set puts the row back.
		return Settings{Model: "", Thresholds: fill(nil), IfDown: DownHold}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	var stored []Threshold
	if len(r.Thresholds) > 0 && string(r.Thresholds) != "{}" {
		_ = json.Unmarshal(r.Thresholds, &stored)
	}
	return Settings{Enabled: r.Enabled, Model: r.Model, Thresholds: fill(stored), IfDown: r.IfDown}, nil
}

// fill gives every category its stored threshold, or the default.
func fill(stored []Threshold) []Threshold {
	out := make([]Threshold, len(Defaults))
	for i, d := range Defaults {
		out[i] = d
		for _, t := range stored {
			if t.Category == d.Category {
				out[i] = t
			}
		}
	}
	return out
}

// ErrTogether refuses a model LiteLLM sends to Together.
var ErrTogether = fault.Invalid("moderation_model", "Choose a model that is not served by Together")

// Set changes the admins' settings. The model must be a chat model
// LiteLLM offers, and not Together's.
func (s *Service) Set(ctx context.Context, in Settings) (Settings, error) {
	for _, t := range in.Thresholds {
		if !slices.Contains(Categories, t.Category) || t.Allow < 0 || t.Block > 1 || t.Allow > t.Block {
			return Settings{}, fault.Invalid("moderation_threshold", "Each category needs allow at most block, both from 0 to 1")
		}
	}
	if in.IfDown != DownPost && in.IfDown != DownHold {
		return Settings{}, fault.Invalid("moderation_if_down", "Choose post or hold")
	}
	in.Model = strings.TrimSpace(in.Model)
	if in.Model != "" {
		models, err := s.Models(ctx)
		if err != nil {
			return Settings{}, err
		}
		if !slices.Contains(models, in.Model) {
			if together, _ := s.together(ctx, in.Model); together {
				return Settings{}, ErrTogether
			}
			return Settings{}, fault.Invalid("moderation_model", "LiteLLM offers no such chat model")
		}
	}
	raw, _ := json.Marshal(fill(in.Thresholds))
	if _, err := store.New(s.pool).SetCommentModeration(ctx, store.SetCommentModerationParams{Enabled: in.Enabled, Model: in.Model,
		Thresholds: raw, IfDown: in.IfDown}); err != nil {
		return Settings{}, err
	}
	return s.Get(ctx)
}

// Models are the chat models the admins may choose: LiteLLM's, without
// Together's.
func (s *Service) Models(ctx context.Context) ([]string, error) {
	if !s.llm.Enabled() {
		return []string{}, nil
	}
	infos, err := s.llm.Infos(ctx, llm.ModeChat)
	if err != nil {
		return nil, fault.New(502, "models_unavailable", "LiteLLM did not list its models")
	}
	out := []string{}
	for _, m := range infos {
		if !isTogether(m) {
			out = append(out, m.Name)
		}
	}
	return out, nil
}

// isTogether: the route's name or the model LiteLLM really calls is
// Together's.
func isTogether(m llm.ModelInfo) bool {
	return strings.HasPrefix(strings.ToLower(m.Upstream), "together_ai/") || strings.Contains(strings.ToLower(m.Name), "together")
}

func (s *Service) together(ctx context.Context, model string) (bool, error) {
	if strings.Contains(strings.ToLower(model), "together") {
		return true, nil
	}
	if !s.llm.Enabled() {
		return false, nil
	}
	m, ok, err := s.llm.Info(ctx, model)
	if err != nil || !ok {
		return false, err
	}
	return isTogether(m), nil
}

// On says whether comments in a space with this mode are checked.
func (s *Service) On(ctx context.Context, mode string) (bool, Settings, error) {
	set, err := s.Get(ctx)
	if err != nil {
		return false, set, err
	}
	switch mode {
	case ModeOn:
		return true, set, nil
	case ModeOff:
		return false, set, nil
	}
	return set.Enabled, set, nil
}

// checkTimeout bounds one model call: a comment waits for it.
const checkTimeout = 20 * time.Second

// Check decides a comment's text under a space's mode. A model that
// cannot be asked (none set up, down, an answer that is not scores, a
// Together model) gives the admins' IfDown: post, or hold with category
// "unavailable". The text goes to the model and nowhere else; it is not
// logged.
func (s *Service) Check(ctx context.Context, mode, text string) (Verdict, error) {
	on, set, err := s.On(ctx, mode)
	if err != nil || !on {
		return Verdict{Action: Post}, err
	}
	scores, err := s.score(ctx, set.Model, text)
	if err != nil {
		s.log.WarnContext(ctx, "moderation: model not asked", "err", err)
		if set.IfDown == DownPost {
			return Verdict{Action: Post}, nil
		}
		return Verdict{Action: Hold, Category: "unavailable"}, nil
	}
	return Decide(scores, set.Thresholds), nil
}

// errNoModel: nothing to ask.
var errNoModel = errors.New("no model set up")

func (s *Service) score(ctx context.Context, model, text string) (Scores, error) {
	if s.cls == nil {
		return nil, errNoModel
	}
	if model == "" {
		ai, err := store.New(s.pool).GetAISettings(ctx)
		if err != nil || ai.Model == "" {
			return nil, errNoModel
		}
		model = ai.Model
	}
	if together, err := s.together(ctx, model); err != nil || together {
		return nil, errors.Join(ErrTogether, err)
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	return s.cls.Score(ctx, model, text)
}

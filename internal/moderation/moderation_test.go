package moderation_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"hearth/internal/moderation"
	"hearth/internal/testenv"
)

// The thresholds split each category's scale as a spam filter's: below
// allow posts, from allow holds, from block refuses; a refusal anywhere
// wins over a hold elsewhere, and the category that decided is named.
func TestDecide(t *testing.T) {
	th := moderation.Defaults
	for _, c := range []struct {
		name   string
		scores moderation.Scores
		action string
		cat    string
	}{
		{"all low", moderation.Scores{moderation.Abuse: 0.1, moderation.Spam: 0.59}, moderation.Post, ""},
		{"at allow holds", moderation.Scores{moderation.Abuse: 0.5}, moderation.Hold, moderation.Abuse},
		{"between holds", moderation.Scores{moderation.Spam: 0.8}, moderation.Hold, moderation.Spam},
		{"at block refuses", moderation.Scores{moderation.Violence: 0.9}, moderation.Block, moderation.Violence},
		{"a block after a hold wins", moderation.Scores{moderation.Abuse: 0.6, moderation.Sexual: 0.95}, moderation.Block, moderation.Sexual},
		{"the first hold names it", moderation.Scores{moderation.Abuse: 0.6, moderation.Spam: 0.7}, moderation.Hold, moderation.Abuse},
		{"self-harm holds early, never refused by default", moderation.Scores{moderation.SelfHarm: 0.99}, moderation.Hold, moderation.SelfHarm},
	} {
		v := moderation.Decide(c.scores, th)
		if v.Action != c.action || v.Category != c.cat {
			t.Errorf("%s: %+v", c.name, v)
		}
	}
	// Tuned: a stricter spam allow holds what the default posts.
	tuned := append([]moderation.Threshold{}, th...)
	tuned[1] = moderation.Threshold{Category: moderation.Spam, Allow: 0.2, Block: 0.4}
	if v := moderation.Decide(moderation.Scores{moderation.Spam: 0.3}, tuned); v.Action != moderation.Hold {
		t.Errorf("tuned: %+v", v)
	}
	if v := moderation.Decide(moderation.Scores{moderation.Spam: 0.4}, tuned); v.Action != moderation.Block {
		t.Errorf("tuned block: %+v", v)
	}
}

// A model's answer is read for its JSON object, fenced or not; a missing
// category or words without one are not scores; values are kept to 0..1.
func TestParse(t *testing.T) {
	s, err := moderation.Parse("```json\n{\"abuse\":0.2,\"spam\":1.4,\"sexual\":0,\"violence\":-1,\"self_harm\":0.1}\n```")
	if err != nil || s[moderation.Abuse] != 0.2 || s[moderation.Spam] != 1 || s[moderation.Violence] != 0 {
		t.Fatalf("%v %v", s, err)
	}
	for _, bad := range []string{"", "no scores here", `{"abuse":0.1}`, `{"abuse":"high","spam":0,"sexual":0,"violence":0,"self_harm":0}`} {
		if _, err := moderation.Parse(bad); err == nil {
			t.Errorf("%q read as scores", bad)
		}
	}
}

// stand is a stand-in classifier: fixed scores, or an error (the model
// down).
type stand struct {
	scores moderation.Scores
	err    error
	asked  int
	model  string
}

func (s *stand) Score(_ context.Context, model, _ string) (moderation.Scores, error) {
	s.asked++
	s.model = model
	return s.scores, s.err
}

// The service: off until the admins turn it on, a space's override both
// ways, the instance's chat model when none is chosen, stored thresholds,
// and the model down giving the admins' choice.
func TestCheck(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	cls := &stand{scores: moderation.Scores{moderation.Spam: 0.7}}
	s := moderation.New(pool, nil, cls, slog.Default())
	check := func(mode string) moderation.Verdict {
		t.Helper()
		v, err := s.Check(ctx, mode, "words")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := check(moderation.ModeDefault); v.Action != moderation.Post || cls.asked != 0 {
		t.Fatalf("off by default: %+v, asked %d", v, cls.asked)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO ai_settings (model) VALUES ('house-model') ON CONFLICT (id) DO UPDATE SET model = 'house-model'"); err != nil {
		t.Fatal(err)
	}
	if v := check(moderation.ModeOn); v.Action != moderation.Hold || v.Category != moderation.Spam || cls.model != "house-model" {
		t.Fatalf("a space's on: %+v with %q", v, cls.model)
	}
	set, err := s.Get(ctx)
	if err != nil || len(set.Thresholds) != len(moderation.Categories) {
		t.Fatalf("%+v %v", set, err)
	}
	set.Enabled = true
	set.Thresholds = []moderation.Threshold{{Category: moderation.Spam, Allow: 0.8, Block: 0.9}}
	if set, err = s.Set(ctx, set); err != nil || set.Thresholds[1].Allow != 0.8 || set.Thresholds[0] != moderation.Defaults[0] {
		t.Fatalf("set: %+v %v", set, err)
	}
	if v := check(moderation.ModeDefault); v.Action != moderation.Post {
		t.Fatalf("a looser spam allow: %+v", v)
	}
	asked := cls.asked
	if v := check(moderation.ModeOff); v.Action != moderation.Post || cls.asked != asked {
		t.Fatalf("a space's off: %+v", v)
	}
	cls.err = errors.New("down")
	if v := check(moderation.ModeDefault); v.Action != moderation.Hold || v.Category != "unavailable" {
		t.Fatalf("down, hold: %+v", v)
	}
	set.IfDown = moderation.DownPost
	if _, err := s.Set(ctx, set); err != nil {
		t.Fatal(err)
	}
	if v := check(moderation.ModeDefault); v.Action != moderation.Post {
		t.Fatalf("down, post: %+v", v)
	}
	// Never a Together model, whether chosen or the instance's.
	set.Model = "together-llama"
	if _, err := s.Set(ctx, set); err == nil {
		t.Fatal("a Together model was accepted")
	}
	cls.err = nil
	set.Model, set.IfDown = "", moderation.DownHold
	if _, err := s.Set(ctx, set); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE ai_settings SET model = 'together_ai/some-model'"); err != nil {
		t.Fatal(err)
	}
	asked = cls.asked
	if v := check(moderation.ModeDefault); v.Action != moderation.Hold || cls.asked != asked {
		t.Fatalf("the instance's Together model was asked: %+v", v)
	}
	// Bad settings are refused.
	set.Thresholds = []moderation.Threshold{{Category: moderation.Abuse, Allow: 0.9, Block: 0.1}}
	if _, err := s.Set(ctx, set); err == nil {
		t.Fatal("allow above block accepted")
	}
}

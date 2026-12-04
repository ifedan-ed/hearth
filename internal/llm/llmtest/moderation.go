package llmtest

import (
	"encoding/json"
	"strings"
)

// moderationTask begins internal/moderation's Instructions: a request
// whose system message starts so is a comment check, not a Copilot turn.
const moderationTask = "Rate a comment for content moderation"

// The words that make the stand-in score a comment high, so tests reach
// each of moderation's outcomes with the built-in thresholds: HoldWord
// scores spam 0.7 (held), BlockWord abuse 0.97 (refused), DownWord
// answers words that are not scores (the model "down").
const (
	HoldWord  = "zorbleflux"
	BlockWord = "grimblesnatch"
	DownWord  = "fizzlewump"
)

// moderation answers a comment check from the comment's words.
func moderation(r Request) (Reply, bool) {
	if len(r.Messages) < 2 || r.Messages[0].Role != "system" || !strings.HasPrefix(r.Messages[0].Text(), moderationTask) {
		return Reply{}, false
	}
	text := strings.ToLower(r.Messages[len(r.Messages)-1].Text())
	if strings.Contains(text, DownWord) {
		return Reply{Text: "I cannot rate this."}, true
	}
	s := map[string]float64{"abuse": 0.01, "spam": 0.02, "sexual": 0, "violence": 0, "self_harm": 0}
	if strings.Contains(text, HoldWord) {
		s["spam"] = 0.7
	}
	if strings.Contains(text, BlockWord) {
		s["abuse"] = 0.97
	}
	raw, _ := json.Marshal(s)
	return Reply{Text: string(raw)}, true
}

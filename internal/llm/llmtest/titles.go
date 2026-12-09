package llmtest

import "strings"

// TitleSystem and RetitleSystem are how the Copilot's title prompts begin
// (internal/copilot titles.go and retitle.go, held equal by its tests).
const (
	TitleSystem   = "Name the conversation that starts with the person's message below"
	RetitleSystem = "You keep a conversation's title current"
)

// NewTopic starts a question that moves a chat to a new subject: the
// stand-in's title check answers with the rest of the question's line as
// the chat's new title.
const NewTopic = "New topic: "

// Titles answers the Copilot's title calls so that tests which do not
// look at titles see none change while a title model is set: a new
// chat's title request gets an empty answer (the chat keeps its first
// words), and a title check answers KEEP unless the latest question
// starts with NewTopic. ok is false for any other request.
func Titles(r Request) (Reply, bool) {
	if len(r.Messages) < 2 || r.Messages[0].Role != "system" {
		return Reply{}, false
	}
	sys := r.Messages[0].Text()
	switch {
	case strings.HasPrefix(sys, TitleSystem):
		return Reply{}, true
	case strings.HasPrefix(sys, RetitleSystem):
		digest := r.Messages[len(r.Messages)-1].Text()
		_, msgs, _ := strings.Cut(digest, "The person's latest messages:\n")
		msgs, _, _ = strings.Cut(msgs, "\n\n")
		lines := strings.Split(strings.TrimSpace(msgs), "\n")
		if last := strings.TrimPrefix(lines[len(lines)-1], "- "); strings.HasPrefix(last, NewTopic) {
			return Reply{Text: strings.TrimPrefix(last, NewTopic)}, true
		}
		return Reply{Text: "KEEP"}, true
	}
	return Reply{}, false
}

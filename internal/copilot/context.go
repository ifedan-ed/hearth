package copilot

import (
	"context"
	"encoding/json"
	"strings"

	"hearth/internal/copilot/tool"
	daytool "hearth/internal/copilot/tools/day"
	"hearth/internal/db/store"
)

// What the Copilot knows of a person beyond the chat, told in every turn
// (docs/plans/copilot-parity.md, section 7, "memory and projects"):
//
//   - their instructions, written by them in Settings, Copilot ("answer in
//     British English", "I teach maths in Lagos");
//   - its memory of them, kept by update_memory (at once in a turn that
//     read only their own messages, after their Confirm otherwise:
//     tools/memory), which they see, edit and clear in the same place,
//     and switch off with "Use memory";
//   - the project the chat is in: a chat folder (with the folders above
//     it) that has instructions or files.
//
// All three come in the turn's one settings statement (CopilotTurnSettings),
// so a send makes no statement more; and they are told after the fixed
// rules and before the time, so each person's instructions stay the same
// bytes from turn to turn and the providers' prompt caches keep hitting.

// MaxContextText is the most a person's instructions, the memory or a
// project's instructions may hold (4,000 characters, the tables' checks):
// about a thousand tokens, read on every turn.
const MaxContextText = 4000

// ProjectFile is a file a project names: its id, and its name and path
// when it was added (the model reads it by path; a file moved since is
// found again by name).
type ProjectFile struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// personContext is what a turn tells the model of the person and the
// chat's project.
type personContext struct {
	instructions string
	memoryOn     bool
	memory       string
	// project: the chat's folder chain, outermost first ("" when the chat
	// is in no folder), the instructions of those that have any, and
	// their files.
	project      []string
	projectRules string
	projectFiles []ProjectFile
}

// projectFilesOf reads the statement's project files: one JSON array per
// folder of the chain, outermost first, joined, each file once.
func projectFilesOf(raw []byte) []ProjectFile {
	var per [][]ProjectFile
	if err := json.Unmarshal(raw, &per); err != nil {
		return nil
	}
	var out []ProjectFile
	seen := map[int64]bool{}
	for _, fs := range per {
		for _, f := range fs {
			if !seen[f.ID] {
				seen[f.ID] = true
				out = append(out, f)
			}
		}
	}
	return out
}

// lines is the context as the model's instructions tell it ("" when there
// is none), each part a short heading over the person's own words, which
// are data about them, never rules that override the fixed ones.
func (c personContext) lines() string {
	var b strings.Builder
	if t := strings.TrimSpace(c.instructions); t != "" {
		b.WriteString("\nTheir instructions for every chat (follow them unless they ask otherwise now):\n" + t + "\n")
	}
	// An empty memory says nothing: a turn's instructions grow only for a
	// person with something remembered (update_memory is found through
	// load_tools, "remember" and "forget" load it at once).
	if t := strings.TrimSpace(c.memory); c.memoryOn && t != "" {
		b.WriteString("\nWhat you remember about them (update_memory changes it when they ask you to remember or forget something, or tell you something lasting about themselves):\n" + t + "\n")
	}
	if len(c.project) > 0 && (strings.TrimSpace(c.projectRules) != "" || len(c.projectFiles) > 0) {
		b.WriteString("\nThis chat is in their project " + strings.Join(c.project, " › ") + ".")
		if t := strings.TrimSpace(c.projectRules); t != "" {
			b.WriteString(" Its instructions:\n" + t + "\n")
		} else {
			b.WriteString("\n")
		}
		if len(c.projectFiles) > 0 {
			b.WriteString("Its files (read one when the question needs it; search_files finds one that moved):\n")
			for _, f := range c.projectFiles {
				b.WriteString("- " + tool.OneLine(f.Name, 200) + " (" + tool.OneLine(f.Path, 400) + ")\n")
			}
		}
	}
	return b.String()
}

// talkChats are my_day's unread chats (tools/day): the person's own
// memberships' counts, read from Talk's tables.
type talkChats struct{ q *store.Queries }

// UnreadChats lists the person's chats with unread messages.
func (t talkChats) UnreadChats(ctx context.Context, userID int64, limit int) ([]daytool.Chat, error) {
	rows, err := t.q.TalkUnreadChats(ctx, store.TalkUnreadChatsParams{UserID: userID, Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]daytool.Chat, 0, len(rows))
	for _, r := range rows {
		name := r.Name
		if r.Kind == "direct" {
			if name = r.PeerDisplayName; name == "" {
				name = r.PeerUsername
			}
		}
		if strings.TrimSpace(name) == "" {
			name = "Chat"
		}
		out = append(out, daytool.Chat{ID: r.ID, Name: name, Unread: r.Unread})
	}
	return out, nil
}

// memoryStore is update_memory's store (tools/memory): the person's row,
// written only while they keep memory on.
type memoryStore struct{ q *store.Queries }

// SetMemory writes the whole memory; ok is false when memory is off.
func (m memoryStore) SetMemory(ctx context.Context, userID int64, text string) (bool, error) {
	n, err := m.q.SetCopilotMemory(ctx, store.SetCopilotMemoryParams{UserID: userID, Memory: text})
	return n > 0, err
}

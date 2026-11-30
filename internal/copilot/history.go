package copilot

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// History: a person's chats listed a page at a time, by folder, pinned
// or archived, and found by their words. Search reads Postgres' own word
// index over what was asked and answered (copilot_messages_words, the
// "simple" configuration: no stemming, so names, doses and codes are
// found as written in any language), on every branch, joined to the
// person's chats in the same statement: nobody's history but their own
// is ever looked at. Tool results are not searched (they are what was
// read, not said); titles are matched as text.

// ListQuery narrows a person's history.
type ListQuery struct {
	// Q: words to find (in titles, questions and answers); empty lists.
	Q string
	// Folder: "" any folder or none, "none" only chats in no folder, or a
	// folder's id.
	Folder string
	// Pinned: nil both, or only pinned / only not pinned.
	Pinned *bool
	// Archived: the archived chats instead of the others.
	Archived bool
	// Before is the page's cursor (ChatList.Next of the page before).
	Before string
	Limit  int
}

// ChatList is a page of a person's history, newest first.
type ChatList struct {
	Chats []ChatInfo `json:"chats"`
	// Next is the cursor of the following page ("": this was the last).
	Next string `json:"next,omitempty"`
}

var errCursor = fault.Invalid("bad_cursor", "That page of the list does not exist")

// Chats lists a page of a person's chats, or the ones whose words match.
func (s *Service) Chats(ctx context.Context, userID int64, lq ListQuery) (ChatList, error) {
	lim := lq.Limit
	if lim <= 0 || lim > 200 {
		return ChatList{}, fault.Invalid("bad_limit", "A page holds 1 to 200 chats")
	}
	var beforeAt *time.Time
	var beforeID int64
	if lq.Before != "" {
		at, id, ok := strings.Cut(lq.Before, ".")
		ns, err1 := strconv.ParseInt(at, 10, 64)
		n, err2 := strconv.ParseInt(id, 10, 64)
		if !ok || err1 != nil || err2 != nil {
			return ChatList{}, errCursor
		}
		t := time.Unix(0, ns)
		beforeAt, beforeID = &t, n
	}
	inFolder, folder := false, (*int64)(nil)
	switch lq.Folder {
	case "":
	case "none":
		inFolder = true
	default:
		id, err := strconv.ParseInt(lq.Folder, 10, 64)
		if err != nil || id <= 0 {
			return ChatList{}, fault.Invalid("bad_folder", "No such folder")
		}
		inFolder, folder = true, &id
	}
	var rows []store.CopilotChat
	var hits map[int64]int64
	if q := strings.TrimSpace(lq.Q); q != "" {
		found, err := s.q.SearchCopilotChats(ctx, store.SearchCopilotChatsParams{UserID: userID, Archived: lq.Archived,
			Query: tsQuery(q), TitleLike: likeEscape(q), InFolder: inFolder, FolderID: folder, Pinned: lq.Pinned,
			BeforeAt: beforeAt, BeforeID: beforeID, Lim: int32(lim + 1)})
		if err != nil {
			return ChatList{}, err
		}
		hits = map[int64]int64{}
		for _, f := range found {
			rows = append(rows, store.CopilotChat{ID: f.ID, UserID: f.UserID, Title: f.Title, ShareToken: f.ShareToken, BusyUntil: f.BusyUntil,
				CreatedAt: f.CreatedAt, UpdatedAt: f.UpdatedAt, FolderID: f.FolderID, Pinned: f.Pinned, Archived: f.Archived,
				LeafRun: f.LeafRun, TitleAuto: f.TitleAuto})
			hits[f.ID] = f.Hit
		}
	} else {
		var err error
		rows, err = s.q.ListCopilotChats(ctx, store.ListCopilotChatsParams{UserID: userID, Archived: lq.Archived, InFolder: inFolder,
			FolderID: folder, Pinned: lq.Pinned, BeforeAt: beforeAt, BeforeID: beforeID, Lim: int32(lim + 1)})
		if err != nil {
			return ChatList{}, err
		}
	}
	out := ChatList{Chats: make([]ChatInfo, 0, min(len(rows), lim))}
	if len(rows) > lim {
		last := rows[lim-1]
		out.Next = fmt.Sprintf("%d.%d", last.UpdatedAt.UnixNano(), last.ID)
		rows = rows[:lim]
	}
	var ids []int64
	for _, r := range rows {
		out.Chats = append(out.Chats, infoOf(r, true))
		if h := hits[r.ID]; h != 0 {
			ids = append(ids, h)
		}
	}
	if hits == nil {
		return out, nil
	}
	snips := map[int64]string{}
	if len(ids) > 0 {
		got, err := s.q.CopilotSnippets(ctx, store.CopilotSnippetsParams{Query: tsQuery(lq.Q), Ids: ids})
		if err != nil {
			return ChatList{}, err
		}
		for _, g := range got {
			snips[g.ID] = g.Snippet
		}
	}
	for i := range out.Chats {
		h := hits[out.Chats[i].ID]
		out.Chats[i].Match = &ChatMatch{Message: h, Snippet: snips[h]}
	}
	return out, nil
}

// tsQuery is a person's words as a text-search query: every word must be
// there, each as a word or the start of one ("dos" finds "dose"), so the
// list narrows as they type. Only letters and digits are kept, so nothing
// they type is read as query syntax. No words: a query matching nothing.
func tsQuery(q string) string {
	words := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) > 12 {
		words = words[:12]
	}
	for i, w := range words {
		words[i] = w + ":*"
	}
	return strings.Join(words, " & ")
}

// likeEscape makes text safe inside ILIKE '%...%'.
func likeEscape(q string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.TrimSpace(q))
}

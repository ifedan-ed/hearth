package copilot

import (
	"context"

	"hearth/internal/db/store"
)

// Owned kinds: what a Copilot path may name ({id} a chat, {folder}, or
// {attachment}). The API's access step (internal/httpapi, access.go)
// checks every such path with Owns before any handler runs, so a person
// reaches only their own (someone else's is "not found", never "not
// allowed": nobody learns what exists). The service's own statements
// filter by the person too; the check in front is the one place a test
// proves it for every operation (TestCopilotAccessMatrix).
const (
	OwnChat       = "chat"
	OwnFolder     = "folder"
	OwnAttachment = "attachment"
)

// Owns says whether a person owns the chat, folder or attachment with
// this id.
func (s *Service) Owns(ctx context.Context, userID int64, kind string, id int64) (bool, error) {
	return s.q.CopilotOwns(ctx, store.CopilotOwnsParams{Kind: kind, Target: id, Owner: userID})
}

package shares

import (
	"context"
	"slices"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// Incoming is a share that reaches the viewer (to them, or to a group or
// team they are in), as Files' Shared, With you lists it: what, from
// whom, when, and where it sits in their files.
type Incoming struct {
	ShareID   int64     `json:"shareId"`
	FileID    int64     `json:"fileId"`
	Type      string    `json:"type" enum:"user,group,team"`
	Name      string    `json:"name"`
	IsDir     bool      `json:"isDir"`
	Mime      string    `json:"mime"`
	Size      int64     `json:"size"`
	MTime     time.Time `json:"mtime"`
	Role      string    `json:"role" enum:"view,edit,custom"`
	Owner     string    `json:"owner"`
	OwnerName string    `json:"ownerName"`
	SharedAt  time.Time `json:"sharedAt"`
	// Path is where it is in the viewer's files ("/Holiday"); empty when
	// it is not there (they removed it from their files).
	Path string `json:"path,omitempty"`
	// Open is where it opens before it is added (files.PendingPoint),
	// for a share neither in their files nor removed by them.
	Open string `json:"open,omitempty"`
	// Also are the further shares of the same item that reach them; Role
	// is what they all give together.
	Also []int64 `json:"also,omitempty"`
}

// SharedWithMe lists the shares reaching actor, newest first. The mount
// table is built first, so every share has its place before it is read.
func (s *Service) SharedWithMe(ctx context.Context, actor files.User) ([]Incoming, error) {
	if _, err := s.files.Stat(ctx, actor, "/"); err != nil {
		return nil, err
	}
	rows, err := s.files.SharesFor(ctx, store.New(s.pool), actor.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Incoming, 0, len(rows))
	for _, r := range rows {
		in := Incoming{ShareID: r.ID, FileID: r.FileID, Type: r.ShareType, Name: r.ItemName, IsDir: r.IsDir, Mime: r.Mime,
			Size: r.Size, MTime: r.Mtime, Role: roleOf(files.Perm(r.Permissions), r.IsDir), Owner: r.OwnerName,
			OwnerName: displayOr(r.OwnerDisplay, r.OwnerName), SharedAt: r.CreatedAt}
		switch {
		case r.Hidden:
		case r.MountPath != nil && *r.MountPath != "":
			in.Path = "/" + strings.Trim(*r.MountPath, "/")
		default:
			in.Open = "/" + files.PendingPoint(r.ID, r.ItemName)
		}
		for _, o := range r.Others {
			in.Also = append(in.Also, o.ID)
		}
		out = append(out, in)
	}
	slices.SortStableFunc(out, func(a, b Incoming) int { return b.SharedAt.Compare(a.SharedAt) })
	return out, nil
}

package files

import (
	"context"
	"slices"
	"strconv"
	"strings"
)

// The two read-only folders over the shares not added to one's files
// (docs/plans/sharing-and-sites.md, "Found before it is added"): PendingRoot
// lists every such share's item, and PendingRoot/<share id> the one item,
// so a file opened from a search or Recent lands in a folder that holds
// it, selected, as any other file does. They are made from the mount
// table alone: nothing is stored for them, and neither is in any listing,
// WebDAV's or the sync API's.

// PendingName is what the person is shown for PendingRoot.
const PendingName = "Shared with you"

// pendingDir answers Stat and List for "/:shared" and "/:shared/<id>"; ok
// is false for any other path (which is then resolved as usual).
func (s *Service) pendingDir(ctx context.Context, u User, p string) (dir Node, children []Node, ok bool, err error) {
	t := strings.Trim(p, "/")
	if u.scope != nil || !IsPending(t) {
		return Node{}, nil, false, nil
	}
	var share int64 // 0: the whole of PendingRoot
	if rest, sub := strings.CutPrefix(t, PendingRoot+"/"); sub {
		if strings.Contains(rest, "/") {
			return Node{}, nil, false, nil
		}
		if share, err = strconv.ParseInt(rest, 10, 64); err != nil || share <= 0 {
			return Node{}, nil, true, ErrNotFound
		}
	}
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return Node{}, nil, true, err
	}
	for _, m := range ms {
		if !m.pending || share != 0 && m.shareID != share && !slices.Contains(m.otherShares, share) || u.hides(m.key, m.root) {
			continue
		}
		n, err := s.Stat(ctx, u, "/"+m.point)
		if err != nil {
			// A share whose item is gone or unreadable is left out, as a
			// folder leaves out a mount it cannot open.
			s.log.WarnContext(ctx, "pending share unavailable", "share", m.shareID, "err", err)
			continue
		}
		children = append(children, n)
	}
	if share != 0 && len(children) == 0 {
		return Node{}, nil, true, ErrNotFound
	}
	dir = Node{Path: "/" + t, Name: PendingName, IsDir: true, Perm: PermRead, NotInMyFiles: true}
	return dir, children, true, nil
}

// ShownPath is a user path as words for a person (a source's place in the
// Copilot's list): a path under PendingRoot reads "/Shared with you/..."
// without the share's number; any other path is itself.
func ShownPath(p string) string {
	t := strings.Trim(p, "/")
	if !IsPending(t) {
		return p
	}
	rest := strings.TrimPrefix(strings.TrimPrefix(t, PendingRoot), "/")
	if _, after, ok := strings.Cut(rest, "/"); ok {
		return "/" + PendingName + "/" + after
	}
	return "/" + PendingName
}

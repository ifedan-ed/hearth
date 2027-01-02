package spaces

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/tables"
	"hearth/internal/tables/cols"
)

// Simple workflows on the scheduler (internal/jobs): approvals and alerts.
//
// An approval asks chosen people to approve something: a page to publish,
// a file or list item waiting under content approval, or a sign-off anyone
// asks for. Any one approver decides, or all must approve (one rejection
// settles it). Approvers are notified at once and reminded at the due
// date; the requester hears the outcome, and the outcome is applied (the
// page published, the file or item approved).
//
// An alert tells someone of changes to a list or library: at once (changes
// in a burst are gathered into one notification a few seconds later) or
// once a day.

// KindSpaces is the kind of notification Spaces sends.
const KindSpaces = "spaces"

type approvalSpec struct {
	target, purpose      string
	targetID, container  int64
	fileETag             *string
	title, message, mode string
	approvers            []int64
	due                  *time.Time
}

type madeApproval struct {
	id int64
	// announce sends the notifications' live events, after commit.
	announce func()
}

// newApproval records an approval and notifies its approvers, in the
// caller's transaction.
func (s *Service) newApproval(ctx context.Context, q *store.Queries, a access, sp approvalSpec) (madeApproval, error) {
	if len(sp.approvers) == 0 {
		return madeApproval{}, fault.Conflict("no_approvers", "Nobody here can approve it")
	}
	if sp.mode != "all" {
		sp.mode = "any"
	}
	ap, err := q.CreateApproval(ctx, store.CreateApprovalParams{SpaceID: a.space.ID, Target: sp.target, Purpose: sp.purpose, TargetID: sp.targetID,
		ContainerID: sp.container, Title: sp.title, Message: strings.TrimSpace(sp.message), RequestedBy: &a.actor.ID,
		Approvers: cols.Uniq(sp.approvers), Mode: sp.mode, DueAt: sp.due, FileEtag: sp.fileETag})
	if err != nil {
		return madeApproval{}, err
	}
	what := map[string]string{"publish": "publishing ", "content": "", "signoff": "a sign-off on "}[sp.purpose]
	name := a.actor.Name
	if name == "" {
		name = "Someone"
	}
	var tells []func()
	for _, u := range ap.Approvers {
		if u == a.actor.ID {
			continue
		}
		tell, err := s.notes.Notify(ctx, q, u, KindSpaces, name+" asks you to approve "+what+sp.title+" ("+a.space.Title+")", "/spaces/approvals")
		if err != nil {
			return madeApproval{}, err
		}
		tells = append(tells, tell)
	}
	if sp.due != nil && s.jobs != nil {
		if _, err := s.jobs.Enqueue(ctx, "spaces.approval_due", "approval:"+strconv.FormatInt(ap.ID, 10), map[string]int64{"id": ap.ID}, *sp.due); err != nil {
			return madeApproval{}, err
		}
	}
	return madeApproval{id: ap.ID, announce: func() {
		for _, t := range tells {
			t()
		}
	}}, nil
}

// askContentApproval asks the owners of what holds an item or file to
// approve it. It returns what to call after commit.
func (s *Service) askContentApproval(ctx context.Context, q *store.Queries, a access, target string, id, container int64, scope *int64, title string, fileETag *string) (func(), error) {
	sc := a.space.ScopeID
	if scope != nil {
		sc = *scope
	}
	approvers, err := acl.UsersAt(ctx, q, sc, acl.Full)
	if err != nil {
		return nil, err
	}
	ap, err := s.newApproval(ctx, q, a, approvalSpec{target: target, purpose: "content", targetID: id, container: container, title: title,
		approvers: approvers, mode: "any", fileETag: fileETag})
	if err != nil {
		return nil, err
	}
	return ap.announce, nil
}

// Approval as the API shows it.
type Approval struct {
	ID          int64      `json:"id"`
	SpaceID     int64      `json:"spaceId"`
	SpaceTitle  string     `json:"spaceTitle"`
	SpaceSlug   string     `json:"spaceSlug"`
	Target      string     `json:"target" enum:"page,file,item"`
	Purpose     string     `json:"purpose" enum:"publish,content,signoff"`
	TargetID    int64      `json:"targetId"`
	ContainerID int64      `json:"containerId,omitempty"`
	Title       string     `json:"title"`
	Message     string     `json:"message"`
	Requester   string     `json:"requester"`
	Mode        string     `json:"mode" enum:"any,all"`
	Status      string     `json:"status" enum:"pending,approved,rejected,cancelled"`
	DueAt       *time.Time `json:"dueAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	DecidedAt   *time.Time `json:"decidedAt,omitempty"`
	// Mine: one is an approver who has not answered yet.
	Mine      bool       `json:"mine"`
	Responses []Response `json:"responses"`
	// Link opens what it is about.
	Link string `json:"link"`
}

// Response is one approver's answer.
type Response struct {
	Name     string    `json:"name"`
	Decision string    `json:"decision" enum:"approved,rejected"`
	Comment  string    `json:"comment"`
	At       time.Time `json:"at"`
}

// Approvals lists what one is asked to approve and what one asked for
// (pending ones, and the last 30 days').
func (s *Service) Approvals(ctx context.Context, actor Actor) ([]Approval, error) {
	q := store.New(s.pool)
	levels, err := s.myScopes(ctx, q, actor)
	if err != nil {
		return nil, err
	}
	if len(levels) == 0 {
		return []Approval{}, nil
	}
	rows, err := q.MyApprovals(ctx, approvalScopes(actor.ID, levels))
	if err != nil {
		return nil, err
	}
	out := make([]Approval, 0, len(rows))
	for _, r := range rows {
		ap := Approval{ID: r.ID, SpaceID: r.SpaceID, SpaceTitle: r.SpaceTitle, SpaceSlug: r.SpaceSlug, Target: r.Target, Purpose: r.Purpose,
			TargetID: r.TargetID, ContainerID: r.ContainerID, Title: r.Title, Message: r.Message, Requester: r.Requester, Mode: r.Mode,
			Status: r.Status, DueAt: r.DueAt, CreatedAt: r.CreatedAt, DecidedAt: r.DecidedAt}
		for _, u := range r.Approvers {
			if u == actor.ID && r.CanDecide && r.Status == "pending" && !r.Answered {
				ap.Mine = true
			}
		}
		ap.Link = linkOf(r.SpaceSlug, r.Target, r.TargetID, r.ContainerID, r.FilePath, r.FileName)
		out = append(out, ap)
	}
	return withResponses(ctx, q, out)
}

// withResponses fills one page of approvals in a single query. Only
// request replies for the records already visible to this person.
func withResponses(ctx context.Context, q *store.Queries, out []Approval) ([]Approval, error) {
	if len(out) == 0 {
		return out, nil
	}
	ids := make([]int64, len(out))
	pos := make(map[int64]int, len(out))
	for i := range out {
		ids[i] = out[i].ID
		pos[out[i].ID] = i
		out[i].Responses = []Response{}
	}
	rows, err := q.ApprovalResponsesFor(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		i, ok := pos[r.ApprovalID]
		if !ok {
			continue
		}
		out[i].Responses = append(out[i].Responses, Response{Name: r.Name, Decision: r.Decision, Comment: r.Comment, At: r.At})
	}
	return out, nil
}

// linkOf is the web app's address of an approval's subject.
func linkOf(slug, target string, id, container int64, path, name string) string {
	base := "/spaces/" + slug
	switch target {
	case "page":
		return base + "/pages/" + strconv.FormatInt(id, 10)
	case "item":
		return base + "/lists/" + strconv.FormatInt(container, 10) + "?item=" + strconv.FormatInt(id, 10)
	case "file":
		if name != "" {
			dir := "/" + strings.TrimPrefix(path, "/")
			if i := strings.LastIndexByte(dir, '/'); i >= 0 {
				dir = dir[:i]
			}
			return base + "/libraries/" + strconv.FormatInt(container, 10) + "?path=" + url.QueryEscape(dir) + "&file=" + url.QueryEscape(name) + "&expectedFileId=" + strconv.FormatInt(id, 10)
		}
		return base + "/libraries/" + strconv.FormatInt(container, 10)
	}
	return base
}

// Lock the reviewed revision before creating or answering a request.
// Requests made before revision tracking cannot attest to today's file.
func lockFileRevision(ctx context.Context, q *store.Queries, id, library int64, expected *string) error {
	tag, err := q.LockApprovalFile(ctx, store.LockApprovalFileParams{FileID: id, LibraryID: library})
	if db.NotFound(err) {
		return fault.NotFound
	}
	if err != nil {
		return err
	}
	if expected == nil || *expected == "" || *expected != tag {
		return fault.Conflict("file_changed", "The document changed. Review it in the library.")
	}
	return nil
}

// Take the same locks in the same order as edits. In particular a vote
// must see every earlier committed vote, even when two arrive together.
func lockRequest(ctx context.Context, q *store.Queries, ap store.SpaceApproval, withdraw bool) error {
	if ap.Status != "pending" {
		return fault.Conflict("approval_settled", "This was settled already")
	}
	var err error
	switch {
	case ap.Target == "page" && ap.Purpose == "publish":
		_, err = q.LockApprovalPage(ctx, store.LockApprovalPageParams{ID: ap.TargetID, SpaceID: ap.SpaceID})
	case !withdraw && ap.Target == "item":
		_, err = q.GetRowForUpdate(ctx, store.GetRowForUpdateParams{ID: ap.TargetID, TableID: ap.ContainerID})
	case !withdraw && ap.Target == "file":
		err = lockFileRevision(ctx, q, ap.TargetID, ap.ContainerID, ap.FileEtag)
	}
	if db.NotFound(err) {
		return fault.NotFound
	}
	if err != nil {
		return err
	}
	status, err := q.LockApprovalStatus(ctx, ap.ID)
	if db.NotFound(err) {
		return fault.NotFound
	}
	if err != nil {
		return err
	}
	if status != "pending" {
		return fault.Conflict("approval_settled", "This was settled already")
	}
	return nil
}

// Check the target's current permissions. A space membership or an old
// invitation alone cannot grant access to restricted items or drafts.
// A signer must see the requested revision. Access to an older approved
// copy suffices only for browsing history.
func (s *Service) approvalAccess(ctx context.Context, q *store.Queries, a access, target string, id, container int64, need acl.Level, fileETag *string, review bool) error {
	switch target {
	case "item":
		t, err := q.GetSpaceTable(ctx, store.GetSpaceTableParams{ID: container, SpaceID: &a.space.ID})
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		r, err := q.GetRow(ctx, store.GetRowParams{ID: id, TableID: t.ID})
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		readable := tables.Readable
		if review {
			readable = tables.CurrentReadable
		}
		if a.at(r.ScopeID, t.ScopeID) < need || !readable(t, s.tableAccess(a, t), r) {
			return fault.NotFound
		}
	case "file":
		l, err := q.GetLibrary(ctx, store.GetLibraryParams{ID: container, SpaceID: a.space.ID})
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		lv := a.at(l.ScopeID)
		if lv < need {
			return fault.NotFound
		}
		e, err := q.GetEntryByID(ctx, id)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		if e.StorageKey != l.StorageKey || (fileETag != nil && (e.IsDir || *fileETag != e.Etag)) {
			return fault.NotFound
		}
		if lv < acl.Edit && l.ContentApproval && !e.IsDir {
			v, err := q.ApprovedSpaceFiles(ctx, []int64{id})
			if err != nil {
				return err
			}
			if len(v) != 1 || v[0].LibraryID != l.ID || v[0].Etag != e.Etag || (fileETag != nil && v[0].VersionID != 0) {
				return fault.NotFound
			}
		}
	case "page":
		p, err := q.GetPage(ctx, store.GetPageParams{ID: id, SpaceID: a.space.ID})
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		lv := a.at(p.ScopeID)
		if lv < need || (lv < acl.Edit && p.PubContent == nil) {
			return fault.NotFound
		}
	default:
		return fault.NotFound
	}
	return nil
}

// Decide records one approver's answer and, when it settles the approval,
// applies the outcome.
func (s *Service) Decide(ctx context.Context, actor Actor, id int64, approve bool, comment string) error {
	decision := "rejected"
	if approve {
		decision = "approved"
	}
	if len([]rune(comment)) > 2000 {
		return fault.Invalid("comment", "At most 2000 characters")
	}
	var after func()
	// The page an approval published, for the hooks.
	var published *Change
	// The list item an approval settled (its table and row): what readers
	// see of it changed either way.
	var item [2]int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		ap, err := q.GetApproval(ctx, id)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		approver := false
		for _, u := range ap.Approvers {
			approver = approver || u == actor.ID
		}
		if !approver {
			return fault.NotFound
		}
		if err := lockRequest(ctx, q, ap, false); err != nil {
			return err
		}
		a, err := s.open(ctx, q, actor, ap.SpaceID)
		if err != nil {
			return err
		}
		need := acl.Full
		if ap.Purpose == "signoff" {
			need = acl.Read
		}
		if err := s.approvalAccess(ctx, q, a, ap.Target, ap.TargetID, ap.ContainerID, need, ap.FileEtag, true); err != nil {
			return err
		}
		if err := q.AddApprovalResponse(ctx, store.AddApprovalResponseParams{ApprovalID: id, UserID: actor.ID, Decision: decision,
			Comment: strings.TrimSpace(comment)}); err != nil {
			return err
		}
		outcome := decision
		if ap.Mode == "all" && decision == "approved" {
			rs, err := q.ApprovalResponses(ctx, id)
			if err != nil {
				return err
			}
			yes := map[int64]bool{}
			for _, r := range rs {
				if r.Decision == "approved" {
					yes[r.UserID] = true
				}
			}
			for _, u := range ap.Approvers {
				if !yes[u] {
					outcome = "" // others still to answer
				}
			}
		}
		if outcome == "" {
			return nil
		}
		after, err = s.settle(ctx, q, ap, outcome, actor, strings.TrimSpace(comment))
		if err != nil {
			return err
		}
		if outcome == "approved" && ap.Target == "page" && ap.Purpose == "publish" {
			published = &Change{SpaceID: ap.SpaceID, PageID: ap.TargetID}
		}
		if ap.Target == "item" && ap.Purpose == "content" {
			item = [2]int64{ap.ContainerID, ap.TargetID}
		}
		return nil
	})
	if err == nil && after != nil {
		after()
	}
	if err == nil && published != nil {
		s.changed(ctx, *published)
	}
	if err == nil && item[1] != 0 {
		s.tables.RowChanged(ctx, item[0], item[1])
	}
	return err
}

// settle closes an approval with its outcome, applies it to the page,
// file or item, and tells the requester. Called in a transaction; returns
// what to send after commit.
func (s *Service) settle(ctx context.Context, q *store.Queries, ap store.SpaceApproval, outcome string, by Actor, comment string) (func(), error) {
	if err := q.SetApprovalStatus(ctx, store.SetApprovalStatusParams{ID: ap.ID, Status: outcome}); err != nil {
		return nil, err
	}
	ok := outcome == "approved"
	var err error
	switch {
	case ap.Target == "page" && ap.Purpose == "publish":
		var p store.SpacePage
		if p, err = q.GetPage(ctx, store.GetPageParams{ID: ap.TargetID, SpaceID: ap.SpaceID}); err == nil {
			if ok {
				_, err = s.publishOf(ctx, q, p, p.ModifiedBy, &by.ID, "Approved")
			} else {
				err = q.SetPageState(ctx, store.SetPageStateParams{ID: p.ID, SpaceID: ap.SpaceID, State: "draft"})
			}
		}
	case ap.Target == "file" && ap.Purpose == "content":
		err = s.decideFile(ctx, q, by, ap.TargetID, ap.ContainerID, ap.Title, outcome, comment)
	case ap.Target == "item" && ap.Purpose == "content":
		err = q.SetRowApproval(ctx, store.SetRowApprovalParams{ID: ap.TargetID, TableID: ap.ContainerID, Approval: &outcome})
		if err == nil && ok && ap.DraftVersion != nil {
			err = q.PublishItemApprovals(ctx, store.PublishItemApprovalsParams{
				TargetID: ap.TargetID, ContainerID: ap.ContainerID, DraftVersion: ap.DraftVersion,
			})
		}
		if err == nil && ok {
			err = s.itemApproved(ctx, q, by, ap.ContainerID, ap.TargetID)
		}
	}
	if err != nil {
		return nil, err
	}
	if ap.RequestedBy == nil || *ap.RequestedBy == by.ID {
		return nil, nil
	}
	verb := map[bool]string{true: " approved ", false: " rejected "}[ok]
	name := by.Name
	if name == "" {
		name = "An approver"
	}
	return s.notes.Notify(ctx, q, *ap.RequestedBy, KindSpaces, name+verb+ap.Title, "/spaces/approvals")
}

// itemApproved tells a list's alerts of an item just approved: its
// readers heard nothing before (as decideFile for a library's file).
func (s *Service) itemApproved(ctx context.Context, q *store.Queries, by Actor, listID, id int64) error {
	t, err := q.GetTable(ctx, listID)
	if err != nil {
		return err
	}
	row, err := q.GetRow(ctx, store.GetRowParams{ID: id, TableID: listID})
	if err != nil {
		return err
	}
	vals := map[string]any{}
	_ = json.Unmarshal(row.Data, &vals)
	s.alert(ctx, q, &t.ID, nil, by, "approved "+titleOf(vals, "an item")+" in "+t.Title, s.itemHearers(ctx, q, t, row, map[int64]tables.Access{}))
	return nil
}

// Cancel withdraws an approval (its requester, or the space's owners). A
// page is a draft again, and a list's item not submitted
// (tables.withdrawn): saving it asks anew.
func (s *Service) Cancel(ctx context.Context, actor Actor, id int64) error {
	var item [2]int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		ap, err := q.GetApproval(ctx, id)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		if ap.RequestedBy == nil || *ap.RequestedBy != actor.ID {
			a, err := s.open(ctx, q, actor, ap.SpaceID)
			if err != nil {
				return err
			}
			if err := acl.Need(a.at(), acl.Full); err != nil {
				return err
			}
		}
		if err := lockRequest(ctx, q, ap, true); err != nil {
			return err
		}
		if ap.Target == "page" && ap.Purpose == "publish" {
			if err := q.SetPageState(ctx, store.SetPageStateParams{ID: ap.TargetID, SpaceID: ap.SpaceID, State: "draft"}); err != nil {
				return err
			}
		}
		if ap.Target == "item" && ap.Purpose == "content" {
			item = [2]int64{ap.ContainerID, ap.TargetID}
		}
		return q.SetApprovalStatus(ctx, store.SetApprovalStatusParams{ID: id, Status: "cancelled"})
	})
	if err == nil && item[1] != 0 {
		s.tables.RowChanged(ctx, item[0], item[1])
	}
	return err
}

// SignOff is a sign-off someone asks for.
type SignOff struct {
	Target string `json:"target" enum:"file,item"`
	// TargetID is the item. Files are selected by path and revision.
	TargetID       int64      `json:"targetId,omitempty"`
	Path           string     `json:"path,omitempty" maxLength:"4096"`
	ExpectedFileID int64      `json:"expectedFileId,omitempty" minimum:"1"`
	ExpectedETag   string     `json:"expectedEtag,omitempty" maxLength:"512"`
	ContainerID    int64      `json:"containerId" doc:"The list or library"`
	Approvers      []int64    `json:"approvers" minItems:"1" maxItems:"20"`
	Mode           string     `json:"mode" enum:"any,all"`
	DueAt          *time.Time `json:"dueAt,omitempty"`
	Message        string     `json:"message,omitempty" maxLength:"2000"`
}

// Check every signer against the same locked row and the single scope
// that governs it. Neither a grant on the parent nor a previous approved
// title lets a reader review an otherwise hidden change.
func (s *Service) itemSignOff(ctx context.Context, q *store.Queries, a access, so SignOff) (string, error) {
	l, err := q.GetSpaceTable(ctx, store.GetSpaceTableParams{ID: so.ContainerID, SpaceID: &a.space.ID})
	if db.NotFound(err) {
		return "", fault.NotFound
	}
	if err != nil {
		return "", err
	}
	it, err := q.GetRowForUpdate(ctx, store.GetRowForUpdateParams{ID: so.TargetID, TableID: l.ID})
	if db.NotFound(err) || (err == nil && !tables.Readable(l, s.tableAccess(a, l), it)) {
		return "", fault.NotFound
	}
	if err != nil {
		return "", err
	}
	if err := acl.Need(a.at(it.ScopeID, l.ScopeID), acl.Edit); err != nil {
		return "", err
	}
	scope := (target{own: it.ScopeID, parents: []*int64{l.ScopeID}}).effective(a)
	ids := cols.Uniq(so.Approvers)
	signers, err := q.ItemSignOffLevels(ctx, store.ItemSignOffLevelsParams{Ids: ids, ScopeID: scope, SpaceID: a.space.ID})
	if err != nil {
		return "", err
	}
	invalid := fault.Invalid("approver", "Every approver must be able to see it")
	if len(signers) != len(ids) {
		return "", invalid
	}
	for _, signer := range signers {
		// The query already resolved the row's effective level.
		access := tables.Access{Actor: tables.Actor{ID: signer.UserID}, Level: acl.Level(signer.Level)}
		if !tables.CurrentReadable(l, access, it) {
			return "", invalid
		}
	}
	vals := map[string]any{}
	_ = json.Unmarshal(it.Data, &vals)
	return titleOf(vals, l.Title), nil
}

// RequestSignOff asks chosen people to sign off a file or item (anyone
// who may edit it). Each approver must be able to read it.
func (s *Service) RequestSignOff(ctx context.Context, actor Actor, spaceID int64, so SignOff) (int64, error) {
	var id int64
	var after func()
	var title string
	var fileETag *string
	if so.Target == "file" {
		// Storage uses its own connections. Resolve the selection before
		// the transaction, then lock it and recheck the grant inside.
		o, err := s.openLibrary(ctx, store.New(s.pool), actor, spaceID, so.ContainerID, acl.Edit)
		if err != nil {
			return 0, err
		}
		n, err := s.files.Stat(ctx, o.fu, so.Path)
		if err != nil {
			return 0, err
		}
		if n.IsDir {
			return 0, fault.Invalid("target", "Choose a file to sign off")
		}
		if (so.ExpectedFileID != 0 && n.ID != so.ExpectedFileID) || (so.ExpectedETag != "" && n.ETag != so.ExpectedETag) {
			return 0, fault.Conflict("file_changed", "The document changed. Review it in the library.")
		}
		so.TargetID, title, fileETag = n.ID, n.Name, &n.ETag
	}
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if fileETag != nil {
			if err := lockFileRevision(ctx, q, so.TargetID, so.ContainerID, fileETag); err != nil {
				return err
			}
		}
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		switch so.Target {
		case "item":
			title, err = s.itemSignOff(ctx, q, a, so)
			if err != nil {
				return err
			}
		case "file":
			if err := s.approvalAccess(ctx, q, a, so.Target, so.TargetID, so.ContainerID, acl.Edit, fileETag, true); err != nil {
				return err
			}
			for _, u := range cols.Uniq(so.Approvers) {
				person, err := q.GetUser(ctx, u)
				if err != nil || person.DisabledAt != nil {
					return fault.Invalid("approver", "Every approver must be able to see it")
				}
				b, err := s.openSpace(ctx, q, Actor{ID: u, Guest: person.Kind == "guest"}, a.space)
				if err != nil || s.approvalAccess(ctx, q, b, so.Target, so.TargetID, so.ContainerID, acl.Read, fileETag, true) != nil {
					return fault.Invalid("approver", "Every approver must be able to see it")
				}
			}
		default:
			return fault.Invalid("target", "Ask for a sign-off on a file or an item")
		}
		if so.DueAt != nil && so.DueAt.Before(time.Now()) {
			return fault.Invalid("due", "The due date has passed")
		}
		ap, err := s.newApproval(ctx, q, a, approvalSpec{target: so.Target, purpose: "signoff", targetID: so.TargetID, container: so.ContainerID,
			title: title, message: so.Message, mode: so.Mode, approvers: so.Approvers, due: so.DueAt, fileETag: fileETag})
		id, after = ap.id, ap.announce
		return err
	})
	if err == nil && after != nil {
		after()
	}
	return id, err
}

// ApprovalsOf lists the approvals of one file or item (those who can see
// it), newest first.
func (s *Service) ApprovalsOf(ctx context.Context, actor Actor, spaceID int64, target string, id int64) ([]Approval, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return nil, err
	}
	if err := acl.Need(a.at(), acl.Read); err != nil {
		return nil, err
	}
	// Match the inbox. An item request or pending file sign-off may discuss
	// a draft hidden from a reader of the previous approved version; so does
	// a request to publish a page or approve a file, whatever came of it.
	rows, err := s.pool.Query(ctx, `SELECT id, container_id, purpose, title, message, mode, status, due_at, created_at, decided_at,
		COALESCE((SELECT COALESCE(NULLIF(u.display_name, ''), u.username) FROM users u WHERE u.id = requested_by), '')
		FROM space_approvals a WHERE space_id = $1 AND target = $2 AND target_id = $3
		  AND CASE
		      WHEN a.target <> 'item' AND a.purpose <> 'signoff' THEN a.requested_by = $5
		           OR EXISTS (SELECT 1 FROM space_approval_targets v WHERE v.approval_id = a.id AND v.scope_id = ANY($4::bigint[]) OFFSET 0)
		      WHEN a.target = 'file' AND a.status <> 'pending' THEN true
		      ELSE EXISTS (SELECT 1 FROM space_approval_targets v WHERE v.approval_id = a.id
		                   AND v.file_current AND (v.published OR v.row_author = $5 OR v.scope_id = ANY($4::bigint[]))
		                   OFFSET 0)
		  END
		ORDER BY id DESC LIMIT 50`, spaceID, target, id, approvalScopes(actor.ID, a.levels).EditScopes, actor.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Approval{}
	for rows.Next() {
		ap := Approval{SpaceID: spaceID, Target: target, TargetID: id}
		if err := rows.Scan(&ap.ID, &ap.ContainerID, &ap.Purpose, &ap.Title, &ap.Message, &ap.Mode, &ap.Status, &ap.DueAt, &ap.CreatedAt, &ap.DecidedAt, &ap.Requester); err != nil {
			return nil, err
		}
		out = append(out, ap)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	checked := map[int64]bool{}
	for _, ap := range out {
		if checked[ap.ContainerID] {
			continue
		}
		if err := s.approvalAccess(ctx, q, a, target, id, ap.ContainerID, acl.Read, nil, false); err != nil {
			return nil, err
		}
		checked[ap.ContainerID] = true
	}
	return withResponses(ctx, q, out)
}

// The same cumulative scope sets drive the inbox and the count. The
// listing already read them for the spaces themselves.
func approvalScopes(userID int64, levels map[int64]acl.Level) store.MyApprovalsParams {
	p := store.MyApprovalsParams{UserID: userID}
	for scope, level := range levels {
		if level >= acl.Read {
			p.ReadScopes = append(p.ReadScopes, scope)
		}
		if level >= acl.Edit {
			p.EditScopes = append(p.EditScopes, scope)
		}
		if level >= acl.Full {
			p.FullScopes = append(p.FullScopes, scope)
		}
	}
	return p
}

// MineWithReviewCount lists visible spaces and the reviews awaiting the
// viewer. Reuse the same grants for requests and moderated comments.
func (s *Service) MineWithReviewCount(ctx context.Context, actor Actor) ([]Space, int64, error) {
	q := store.New(s.pool)
	levels, err := s.myScopes(ctx, q, actor)
	if err != nil {
		return nil, 0, err
	}
	if len(levels) == 0 {
		return []Space{}, 0, nil
	}
	list, err := s.mineWithScopes(ctx, q, levels)
	if err != nil {
		return nil, 0, err
	}
	args := approvalScopes(actor.ID, levels)
	count, err := q.CountMyPendingApprovals(ctx, store.CountMyPendingApprovalsParams{
		UserID: args.UserID, FullScopes: args.FullScopes, EditScopes: args.EditScopes, ReadScopes: args.ReadScopes,
	})
	if err != nil {
		return nil, 0, err
	}
	if len(args.FullScopes) != 0 {
		held, err := q.CountHeldPageComments(ctx, args.FullScopes)
		if err != nil {
			return nil, 0, err
		}
		count += held
	}
	return list, count, nil
}

// ----------------------------------------------------------------- alerts --

// Alert is one's alert on a list or library.
type Alert struct {
	ListID    int64 `json:"listId,omitempty"`
	LibraryID int64 `json:"libraryId,omitempty"`
	// Frequency: now or daily; empty (when setting) stops the alert.
	Frequency string `json:"frequency,omitempty" enum:"now,daily,"`
}

// Alerts lists one's alerts on a space.
func (s *Service) Alerts(ctx context.Context, actor Actor, spaceID int64) ([]Alert, error) {
	q := store.New(s.pool)
	if _, err := s.open(ctx, q, actor, spaceID); err != nil {
		return nil, err
	}
	rows, err := q.MyAlerts(ctx, store.MyAlertsParams{UserID: actor.ID, SpaceID: &spaceID})
	if err != nil {
		return nil, err
	}
	out := make([]Alert, len(rows))
	for i, r := range rows {
		out[i] = Alert{Frequency: r.Frequency}
		if r.ListID != nil {
			out[i].ListID = *r.ListID
		}
		if r.LibraryID != nil {
			out[i].LibraryID = *r.LibraryID
		}
	}
	return out, nil
}

// SetAlert asks to be told of changes to a list or library (frequency
// "now" or "daily"), or stops ("" frequency). One must be able to read it.
func (s *Service) SetAlert(ctx context.Context, actor Actor, spaceID int64, al Alert) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		// What the alert is on: a list or a library of this space.
		var listID, libID *int64
		var scope *int64
		switch {
		case al.ListID != 0 && al.LibraryID == 0:
			t, err := q.GetSpaceTable(ctx, store.GetSpaceTableParams{ID: al.ListID, SpaceID: &spaceID})
			if db.NotFound(err) {
				return fault.NotFound
			}
			if err != nil {
				return err
			}
			listID, scope = &t.ID, t.ScopeID
		case al.LibraryID != 0 && al.ListID == 0:
			l, err := library(ctx, q, a, al.LibraryID)
			if err != nil {
				return err
			}
			libID, scope = &l.ID, l.ScopeID
		default:
			return fault.Invalid("column_owner", "Name a list or a library")
		}
		if err := acl.Need(a.at(scope), acl.Read); err != nil {
			return err
		}
		if al.Frequency == "" {
			return q.DeleteAlert(ctx, store.DeleteAlertParams{UserID: actor.ID, ListID: listID, LibraryID: libID})
		}
		if al.Frequency != "now" && al.Frequency != "daily" {
			return fault.Invalid("frequency", "Now or daily")
		}
		if err := q.SetAlert(ctx, store.SetAlertParams{UserID: actor.ID, ListID: listID, LibraryID: libID, Frequency: al.Frequency}); err != nil {
			return err
		}
		return q.UpdateAlertFrequency(ctx, store.UpdateAlertFrequencyParams{UserID: actor.ID, ListID: listID, LibraryID: libID, Frequency: al.Frequency})
	})
}

// alert queues a line for everyone with an alert on a list or library
// (not the person who made the change), and schedules the "at once"
// ones a few seconds later, so a burst of changes is one notification.
// hears says who may hear of it (nil: everyone who reads the list or
// library). Failures are logged: an alert never fails the change.
func (s *Service) alert(ctx context.Context, q *store.Queries, listID, libraryID *int64, by Actor, line string, hears func(userID int64) bool) {
	rows, err := q.AlertsFor(ctx, store.AlertsForParams{ListID: listID, LibraryID: libraryID})
	if err != nil {
		s.log.ErrorContext(ctx, "spaces: alerts not read", "err", err)
		return
	}
	who := by.Name
	if who == "" {
		if u, err := q.GetUser(ctx, by.ID); err == nil {
			who = u.DisplayName
			if who == "" {
				who = u.Username
			}
		}
	}
	for _, al := range rows {
		if al.UserID == by.ID || (hears != nil && !hears(al.UserID)) {
			continue
		}
		if err := q.QueueAlert(ctx, store.QueueAlertParams{ID: al.ID, Line: who + " " + line}); err != nil {
			s.log.ErrorContext(ctx, "spaces: alert not queued", "err", err)
			continue
		}
		if al.Frequency == "now" && s.jobs != nil {
			key := "alert:" + strconv.FormatInt(al.ID, 10)
			if _, err := s.jobs.Enqueue(ctx, "spaces.alert", key, map[string]int64{"id": al.ID}, time.Now().Add(5*time.Second)); err != nil {
				s.log.ErrorContext(ctx, "spaces: alert not scheduled", "err", err)
			}
		}
	}
}

// libraryHearers are the people with at least a level in a library.
func (s *Service) libraryHearers(ctx context.Context, q *store.Queries, libraryID int64, min acl.Level) func(userID int64) bool {
	if min <= acl.Read {
		return nil
	}
	return func(userID int64) bool {
		lib, err := q.LibraryByID(ctx, libraryID)
		if err != nil {
			return false
		}
		a, err := s.openAs(ctx, q, userID, lib.SpaceID)
		return err == nil && a.at(lib.ScopeID) >= min
	}
}

// itemHearers are the people who see an item as it is now: what the list
// hides from someone (others' items, an item with its own permissions, a
// change waiting for approval) its alerts do not tell them either. Each
// person's access is kept in known, so a paste of many items asks once.
func (s *Service) itemHearers(ctx context.Context, q *store.Queries, t store.TblTable, row store.TblRow, known map[int64]tables.Access) func(userID int64) bool {
	return func(userID int64) bool {
		ta, ok := known[userID]
		if !ok {
			if a, err := s.openAs(ctx, q, userID, *t.SpaceID); err == nil {
				ta = s.tableAccess(a, t)
			}
			known[userID] = ta
		}
		return tables.CurrentReadable(t, ta, row)
	}
}

// openAs opens a space as someone other than the person acting.
func (s *Service) openAs(ctx context.Context, q *store.Queries, userID, spaceID int64) (access, error) {
	u, err := q.GetUser(ctx, userID)
	if err != nil {
		return access{}, err
	}
	return s.open(ctx, q, Actor{ID: userID, Guest: u.Kind == "guest"}, spaceID)
}

// sendAlert sends one alert's queued lines as one notification, if its
// owner can still read the list or library.
func (s *Service) sendAlert(ctx context.Context, id int64) error {
	var after func()
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		al, err := q.LockAlert(ctx, id)
		if db.NotFound(err) {
			return nil
		}
		if err != nil || len(al.Pending) == 0 {
			return err
		}
		if err := q.ClearAlert(ctx, id); err != nil {
			return err
		}
		var spaceID int64
		var scope *int64
		var title, link string
		if al.ListID != nil {
			row, err := q.SpaceTableWithSlug(ctx, *al.ListID)
			if err != nil {
				return err
			}
			spaceID, scope, title = *row.SpaceID, row.ScopeID, row.Title
			link = "/spaces/" + row.SpaceSlug + "/lists/" + strconv.FormatInt(row.ID, 10)
		} else {
			row, err := q.LibraryByID(ctx, *al.LibraryID)
			if err != nil {
				return err
			}
			space, err := q.GetSpace(ctx, row.SpaceID)
			if err != nil {
				return err
			}
			spaceID, scope, title = row.SpaceID, row.ScopeID, row.Title
			link = "/spaces/" + space.Slug + "/libraries/" + strconv.FormatInt(row.ID, 10)
		}
		a, err := s.openAs(ctx, q, al.UserID, spaceID)
		if err != nil || a.at(scope) < acl.Read {
			return nil // no longer theirs to read
		}
		subject := al.Pending[len(al.Pending)-1]
		if n := len(al.Pending); n > 1 {
			subject = strconv.Itoa(n) + " changes in " + title + ": " + strings.Join(al.Pending[max(0, n-3):], "; ")
		}
		if len([]rune(subject)) > 400 {
			subject = string([]rune(subject)[:399]) + "…"
		}
		after, err = s.notes.Notify(ctx, q, al.UserID, KindSpaces, subject, link)
		return err
	})
	if err == nil && after != nil {
		after()
	}
	return err
}

// ------------------------------------------------------------------- jobs --

func (s *Service) registerJobs() {
	s.jobs.Register(jobs.Kind{Name: "spaces.alert", Handler: func(ctx context.Context, raw json.RawMessage) error {
		var p struct{ ID int64 }
		if err := json.Unmarshal(raw, &p); err != nil {
			return jobs.Permanent(err)
		}
		return s.sendAlert(ctx, p.ID)
	}})
	// The daily summaries.
	s.jobs.Register(jobs.Kind{Name: "spaces.alerts_daily", Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		ids, err := store.New(s.pool).DueDigests(ctx)
		if err != nil {
			return err
		}
		// One that fails is tried again with the job; the others are sent.
		var failed []error
		for _, id := range ids {
			failed = append(failed, s.sendAlert(ctx, id))
		}
		return errors.Join(failed...)
	}})
	// A reminder at an approval's due date to those who have not answered.
	s.jobs.Register(jobs.Kind{Name: "spaces.approval_due", Handler: func(ctx context.Context, raw json.RawMessage) error {
		var p struct{ ID int64 }
		if err := json.Unmarshal(raw, &p); err != nil {
			return jobs.Permanent(err)
		}
		return s.remind(ctx, p.ID)
	}})
	// Files of libraries whose space was deleted.
	sweep := func(ctx context.Context, _ json.RawMessage) error { return s.Sweep(ctx) }
	s.jobs.Register(jobs.Kind{Name: "spaces.sweep", Every: 6 * time.Hour, Timeout: 30 * time.Minute, Handler: sweep})
	s.jobs.Register(jobs.Kind{Name: "spaces.sweep_now", Timeout: 30 * time.Minute, Handler: sweep})
	s.registerTrashJob()
}

func (s *Service) remind(ctx context.Context, id int64) error {
	var tells []func()
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		ap, err := q.GetApproval(ctx, id)
		if db.NotFound(err) || (err == nil && (ap.Status != "pending" || (ap.Target == "file" && ap.FileEtag == nil))) {
			return nil
		}
		if err != nil {
			return err
		}
		rs, err := q.ApprovalResponses(ctx, id)
		if err != nil {
			return err
		}
		answered := map[int64]bool{}
		for _, r := range rs {
			answered[r.UserID] = true
		}
		for _, u := range ap.Approvers {
			if answered[u] {
				continue
			}
			person, err := q.GetUser(ctx, u)
			if db.NotFound(err) || (err == nil && person.DisabledAt != nil) {
				continue
			}
			if err != nil {
				return err
			}
			a, err := s.open(ctx, q, Actor{ID: u, Guest: person.Kind == "guest"}, ap.SpaceID)
			if err == nil {
				need := acl.Full
				if ap.Purpose == "signoff" {
					need = acl.Read
				}
				err = s.approvalAccess(ctx, q, a, ap.Target, ap.TargetID, ap.ContainerID, need, ap.FileEtag, true)
			}
			if errors.Is(err, fault.NotFound) {
				continue
			}
			if err != nil {
				return err
			}
			tell, err := s.notes.Notify(ctx, q, u, KindSpaces, "Due now: please approve "+ap.Title, "/spaces/approvals")
			if err != nil {
				return err
			}
			tells = append(tells, tell)
		}
		return nil
	})
	if err == nil {
		for _, t := range tells {
			t()
		}
	}
	return err
}

// sweepSoon runs the sweep shortly after a space or library is deleted.
func (s *Service) sweepSoon(ctx context.Context) {
	if s.jobs == nil {
		return
	}
	if _, err := s.jobs.Enqueue(ctx, "spaces.sweep_now", "sweep", nil, time.Now().Add(10*time.Second)); err != nil {
		s.log.WarnContext(ctx, "spaces: sweep not scheduled", "err", err)
	}
}

// Sweep removes the files of libraries that no longer exist (their
// library, space or team was deleted).
func (s *Service) Sweep(ctx context.Context) error {
	keys, err := store.New(s.pool).OrphanLibraryKeys(ctx)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if err := s.files.PurgeStorage(ctx, k); err != nil {
			return err
		}
	}
	return nil
}

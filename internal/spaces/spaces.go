// Package spaces is Hearth's SharePoint (phase 4, docs/spaces.md): team
// spaces made with each team, communication spaces and hubs; pages built from
// blocks with drafts, versions and approval; news and wiki pages; document
// libraries over the files system with columns, views, check-out, content
// approval, retention and holds; lists with every column kind, views, forms
// and item permissions; and simple workflows (approvals and alerts) on the
// scheduler.
//
// Every rule is here, never in the HTTP handlers: each operation opens the
// space for the person asking (one query gives their level in every scope of
// the space), then asks for the level it needs on the object's effective
// scope. Something one cannot read answers 404, as Hearth does everywhere.
package spaces

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/unicode/norm"

	"hearth/internal/acl"
	"hearth/internal/comments"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jobs"
	hmail "hearth/internal/mail"
	"hearth/internal/moderation"
	"hearth/internal/notifications"
	"hearth/internal/publink"
	"hearth/internal/tables"
)

// Actor is who is asking.
type Actor struct {
	ID    int64
	Name  string
	Guest bool
}

func (a Actor) files() files.User { return files.User{ID: a.ID, Guest: a.Guest} }

// Options are the module's settings (internal/config).
type Options struct {
	// EmbedHosts are the hosts an embed block may show (SPACES_EMBED_HOSTS);
	// empty: no embeds.
	EmbedHosts []string
}

// Service is the Spaces module.
type Service struct {
	pool   *pgxpool.Pool
	tables *tables.Service
	files  *files.Service
	notes  *notifications.Service
	jobs   *jobs.Runner
	hub    *events.Hub
	log    *slog.Logger
	opt    Options
	// hooks hear what readers can find changing (hook.go).
	hooks []Hook
	// links keeps the public links of spaces published to the web
	// (publish.go); nil: publishing is off.
	links *publink.Service
	// comments writes pages' comments; mod checks them (nil: never).
	comments *comments.Service
	mod      *moderation.Service
	// joins counts a person's requests to join (join.go; nil: uncounted);
	// later does their work after the answer.
	joins publink.Allower
	later hmail.Later
}

// Deps is what the Service is built from.
type Deps struct {
	Pool *pgxpool.Pool
	// Tables is the rows engine a space's lists are tables of.
	Tables  *tables.Service
	Files   *files.Service
	Notes   *notifications.Service
	Jobs    *jobs.Runner
	Hub     *events.Hub
	Log     *slog.Logger
	Options Options
	// Links: the public links (publish.go).
	Links *publink.Service
	// Comments writes comments under pages; Moderation checks them
	// (comments.go; nil: comments post unchecked).
	Comments   *comments.Service
	Moderation *moderation.Service
	// Joins limits how often a person asks to join spaces (JoinsPerDay).
	Joins publink.Allower
}

// New makes the Service and registers its hooks on the files system (the
// libraries' guard, observer and mounts in Files), its jobs, and its
// answer to the Tables app for a space's lists.
func New(d Deps) *Service {
	s := &Service{pool: d.Pool, tables: d.Tables, files: d.Files, notes: d.Notes, jobs: d.Jobs, hub: d.Hub, log: d.Log, opt: d.Options, links: d.Links,
		comments: d.Comments, mod: d.Moderation, joins: d.Joins}
	if s.comments == nil {
		s.comments = comments.New(d.Notes)
	}
	if s.files != nil {
		// Libraries live on "lib:" storages, and on "tf:" ones where a team
		// folder became a space's library (sharing step S5).
		s.files.SetHooks("lib", libraryGuard{s}, libraryObserver{s}, s.filesMounts)
		s.files.SetHooks("tf", libraryGuard{s}, libraryObserver{s}, nil)
		s.files.SetReach(s.libraryReach)
		s.files.SetLibraryRights(libraryRights)
	}
	if s.jobs != nil {
		s.registerJobs()
	}
	if s.tables != nil {
		// The Tables app serves a space's lists through Spaces' rules.
		s.tables.SetSpaceAccess(s)
	}
	return s
}

// ----------------------------------------------------------------- access --

// access is what one request knows about one space and the person asking:
// the space, and their level in each of its scopes.
type access struct {
	space  store.Space
	levels map[int64]acl.Level
	actor  Actor
}

// at is the level on an object whose own scope, or its parents', may be
// set: the first non-nil scope given wins (an item's, then its list's),
// else the space's own.
func (a access) at(scopes ...*int64) acl.Level {
	for _, sc := range scopes {
		if sc != nil {
			return a.levels[*sc]
		}
	}
	return a.levels[a.space.ScopeID]
}

// open loads a space for the person asking. Someone with no level in any of
// its scopes does not learn it exists.
func (s *Service) open(ctx context.Context, q *store.Queries, actor Actor, spaceID int64) (access, error) {
	space, err := q.GetSpace(ctx, spaceID)
	if db.NotFound(err) {
		return access{}, fault.NotFound
	}
	if err != nil {
		return access{}, err
	}
	return s.openSpace(ctx, q, actor, space)
}

func (s *Service) openSpace(ctx context.Context, q *store.Queries, actor Actor, space store.Space) (access, error) {
	rows, err := q.SpaceScopeLevels(ctx, store.SpaceScopeLevelsParams{SpaceID: space.ID, UserID: actor.ID, Guest: actor.Guest})
	if err != nil {
		return access{}, err
	}
	if len(rows) == 0 {
		return access{}, fault.NotFound
	}
	a := access{space: space, levels: make(map[int64]acl.Level, len(rows)), actor: actor}
	for _, r := range rows {
		a.levels[r.ScopeID] = acl.Level(r.Level)
	}
	return a, nil
}

// readableScopes lists the scopes of the space one may at least read.
func (a access) readableScopes() []int64 {
	out := make([]int64, 0, len(a.levels))
	for sc, l := range a.levels {
		if l >= acl.Read {
			out = append(out, sc)
		}
	}
	return out
}

// ------------------------------------------------------------------ spaces --

// Link is one entry of a space's navigation or a links block.
type Link struct {
	Title string `json:"title" maxLength:"100"`
	URL   string `json:"url" maxLength:"2000"`
}

// Space as the API shows it.
type Space struct {
	ID           int64  `json:"id"`
	Slug         string `json:"slug"`
	Title        string `json:"title"`
	Description  string `json:"description"`
	Kind         string `json:"kind" enum:"team,communication"`
	Template     string `json:"template"`
	TeamID       int64  `json:"teamId,omitempty"`
	TeamName     string `json:"teamName,omitempty"`
	IsHub        bool   `json:"isHub"`
	HubID        int64  `json:"hubId,omitempty"`
	HubTitle     string `json:"hubTitle,omitempty"`
	Nav          []Link `json:"nav"`
	PageApproval bool   `json:"pageApproval"`
	HomePageID   int64  `json:"homePageId,omitempty"`
	// MembersShare: people who can edit may share its files too (a
	// space's one sharing switch; managers always may).
	MembersShare bool `json:"membersShare"`
	// Comments under its pages: off, members (Can edit) or readers
	// (anyone who can view the page); Moderation: the admins' setting
	// (default), on or off (comments.go).
	Comments   string    `json:"comments" enum:"off,members,readers"`
	Moderation string    `json:"moderation" enum:"default,on,off"`
	Level      string    `json:"level" enum:"none,read,edit,full"`
	CreatedAt  time.Time `json:"createdAt"`
}

func spaceOut(r store.Space, level acl.Level, teamName, hubTitle string) Space {
	out := Space{ID: r.ID, Slug: r.Slug, Title: r.Title, Description: r.Description, Kind: r.Kind, Template: r.Template,
		TeamName: teamName, IsHub: r.IsHub, HubTitle: hubTitle, PageApproval: r.PageApproval, MembersShare: r.MembersShare, Level: level.String(),
		CreatedAt: r.CreatedAt, Nav: []Link{}, Comments: r.Comments, Moderation: r.Moderation}
	if r.TeamID != nil {
		out.TeamID = *r.TeamID
	}
	if r.HubID != nil {
		out.HubID = *r.HubID
	}
	if r.HomePageID != nil {
		out.HomePageID = *r.HomePageID
	}
	_ = json.Unmarshal(r.Nav, &out.Nav)
	return out
}

// Mine lists the spaces one can read, hubs first marked.
func (s *Service) Mine(ctx context.Context, actor Actor) ([]Space, error) {
	q := store.New(s.pool)
	levels, err := s.myScopes(ctx, q, actor)
	if err != nil {
		return nil, err
	}
	return s.mineWithScopes(ctx, q, levels)
}

func (s *Service) mineWithScopes(ctx context.Context, q *store.Queries, levels map[int64]acl.Level) ([]Space, error) {
	scopes := make([]int64, 0, len(levels))
	for sc := range levels {
		scopes = append(scopes, sc)
	}
	rows, err := q.SpacesByScopes(ctx, scopes)
	if err != nil {
		return nil, err
	}
	out := make([]Space, len(rows))
	for i, r := range rows {
		out[i] = spaceOut(store.Space{ID: r.ID, TeamID: r.TeamID, Kind: r.Kind, Template: r.Template, Slug: r.Slug, Title: r.Title,
			Description: r.Description, ScopeID: r.ScopeID, IsHub: r.IsHub, HubID: r.HubID, Nav: r.Nav, PageApproval: r.PageApproval,
			HomePageID: r.HomePageID, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, MembersShare: r.MembersShare,
			Comments: r.Comments, Moderation: r.Moderation}, levels[r.ScopeID], r.TeamName, r.HubTitle)
	}
	return out, nil
}

// myScopes is one's level in every scope of every space that grants one.
func (s *Service) myScopes(ctx context.Context, q *store.Queries, actor Actor) (map[int64]acl.Level, error) {
	rows, err := q.ScopesOfUser(ctx, store.ScopesOfUserParams{UserID: actor.ID, Guest: actor.Guest})
	if err != nil {
		return nil, err
	}
	out := make(map[int64]acl.Level, len(rows))
	for _, r := range rows {
		out[r.ScopeID] = acl.Level(r.Level)
	}
	return out, nil
}

// HasApp reports whether Spaces belongs in a person's app menu: they are in
// a team with a space, or a space names them (or their group or team).
func (s *Service) HasApp(ctx context.Context, userID int64) (bool, error) {
	return store.New(s.pool).HasSpacesApp(ctx, userID)
}

// Home is everything a space's first screen needs, in one answer: the space,
// its hub (for the hub's navigation) and the home page.
type Home struct {
	Space Space  `json:"space"`
	Hub   *Space `json:"hub,omitempty"`
	Page  *Page  `json:"page,omitempty"`
	// ChatRoomID: a team space's chat in Talk (a group open to the
	// team), shown as Chat in the space's navigation.
	ChatRoomID int64 `json:"chatRoomId,omitempty"`
}

// At opens a space by its address, with its hub and home page.
func (s *Service) At(ctx context.Context, actor Actor, slug string) (Home, error) {
	q := store.New(s.pool)
	row, err := q.GetSpaceBySlug(ctx, slug)
	if db.NotFound(err) {
		return Home{}, fault.NotFound
	}
	if err != nil {
		return Home{}, err
	}
	a, err := s.openSpace(ctx, q, actor, row)
	if err != nil {
		return Home{}, err
	}
	out := Home{}
	if out.Space, err = s.spaceView(ctx, q, a); err != nil {
		return Home{}, err
	}
	if row.HubID != nil {
		if hub, err := q.GetSpace(ctx, *row.HubID); err == nil {
			h := spaceOut(hub, acl.None, "", "")
			// The hub's links show to everyone in a joined space; the hub
			// itself may not be readable, so its level is not told.
			h.Level = ""
			out.Hub = &h
		}
	}
	if row.TeamID != nil {
		if id, err := q.TeamChatRoom(ctx, row.TeamID); err == nil {
			out.ChatRoomID = id
		} else if !db.NotFound(err) {
			return Home{}, err
		}
	}
	if row.HomePageID != nil {
		if p, err := s.page(ctx, q, a, *row.HomePageID, false); err == nil {
			out.Page = &p
		} else if f, ok := fault.As(err); !ok || f.Status != 404 {
			return Home{}, err
		}
	}
	return out, nil
}

func (s *Service) spaceView(ctx context.Context, q *store.Queries, a access) (Space, error) {
	team, hub := "", ""
	if a.space.TeamID != nil {
		if t, err := q.GetTeam(ctx, *a.space.TeamID); err == nil {
			team = t.Name
		}
	}
	if a.space.HubID != nil {
		if h, err := q.GetSpace(ctx, *a.space.HubID); err == nil {
			hub = h.Title
		}
	}
	return spaceOut(a.space, a.at(), team, hub), nil
}

// Get is one space.
func (s *Service) Get(ctx context.Context, actor Actor, id int64) (Space, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, id)
	if err != nil {
		return Space{}, err
	}
	if err := acl.Need(a.at(), acl.Read); err != nil {
		return Space{}, err
	}
	return s.spaceView(ctx, q, a)
}

// NewSpace is what making a communication space takes.
type NewSpace struct {
	Title       string `json:"title" maxLength:"100"`
	Description string `json:"description,omitempty" maxLength:"1000"`
	// Template: topic (news, events, links), showcase (pictures and
	// text), blank, or a use made ready (uses.go): family, club,
	// project, class.
	Template string `json:"template" enum:"topic,showcase,blank,family,club,project,class"`
	// Everyone: every account (not guests) may read it, as an intranet.
	Everyone bool `json:"everyone,omitempty"`
}

// Create makes a communication space, its maker its owner. Guests cannot.
func (s *Service) Create(ctx context.Context, actor Actor, n NewSpace) (Space, error) {
	if actor.Guest {
		return Space{}, fault.Forbidden
	}
	title, desc, err := cleanSpace(n.Title, n.Description)
	if err != nil {
		return Space{}, err
	}
	if !validTemplate("communication", n.Template) {
		return Space{}, fault.Invalid("space_template", "Unknown template")
	}
	var id int64
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		grants := []grantRow{{kind: "user", id: actor.ID, level: acl.Full}}
		if n.Everyone {
			grants = append(grants, grantRow{kind: "everyone", level: acl.Read})
		}
		space, err := s.makeSpace(ctx, q, nil, "communication", n.Template, title, desc, &actor.ID, grants)
		id = space.ID
		return err
	})
	if err != nil {
		return Space{}, err
	}
	// Its template's home page is published.
	s.changed(ctx, Change{SpaceID: id})
	return s.Get(ctx, actor, id)
}

// grantRow is one grant to write.
type grantRow struct {
	kind  string
	id    int64
	level acl.Level
}

// makeSpace writes a space, its scope and grants, and its template's first
// pages, libraries and lists, in the caller's transaction.
func (s *Service) makeSpace(ctx context.Context, q *store.Queries, teamID *int64, kind, template, title, desc string, creator *int64, grants []grantRow) (store.Space, error) {
	slug, err := freeSlug(ctx, q, title)
	if err != nil {
		return store.Space{}, err
	}
	// The scope is made first, of no space, and tied to the space once the
	// space has its id.
	scope, err := acl.NewScope(ctx, q, nil)
	if err != nil {
		return store.Space{}, err
	}
	space, err := q.CreateSpace(ctx, store.CreateSpaceParams{TeamID: teamID, Kind: kind, Template: template, Slug: slug, Title: title,
		Description: desc, ScopeID: scope, CreatedBy: creator})
	if err != nil {
		return store.Space{}, err
	}
	if _, err := q.SetScopeSpace(ctx, store.SetScopeSpaceParams{ID: scope, SpaceID: &space.ID}); err != nil {
		return store.Space{}, err
	}
	for _, g := range grants {
		if err := acl.Give(ctx, q, scope, g.kind, g.id, g.level); err != nil {
			return store.Space{}, err
		}
	}
	if err := s.applyTemplate(ctx, q, space, creator); err != nil {
		return store.Space{}, err
	}
	return q.GetSpace(ctx, space.ID)
}

// TeamCreated makes a team's space in the team's own transaction
// (internal/teams calls it): the team's owners and admins have full
// control, its members edit.
func (s *Service) TeamCreated(ctx context.Context, q *store.Queries, teamID int64, name, description string, creator *int64) error {
	title, desc, err := cleanSpace(name, description)
	if err != nil {
		return err
	}
	_, err = s.makeSpace(ctx, q, &teamID, "team", "team", title, desc, creator,
		[]grantRow{{kind: "team_admins", id: teamID, level: acl.Full}, {kind: "team", id: teamID, level: acl.Edit}})
	return err
}

// TeamDeletable refuses to delete a team whose space has a library, or a
// file in one, that is kept (internal/teams asks it).
func (s *Service) TeamDeletable(ctx context.Context, q *store.Queries, teamID, user int64) error {
	sp, err := q.SpaceOfTeam(ctx, &teamID)
	if db.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	return s.librariesDeletable(ctx, q, sp.ID, user)
}

// EnsureTeamSpaces makes the spaces of teams that have none (teams made
// before Spaces existed). Run at start-up; safe on several instances (a
// team's space is unique, so a second maker's transaction fails and is
// skipped).
func (s *Service) EnsureTeamSpaces(ctx context.Context) error {
	rows, err := store.New(s.pool).TeamsWithoutSpace(ctx)
	if err != nil {
		return err
	}
	for _, t := range rows {
		err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
			return s.TeamCreated(ctx, q, t.ID, t.Name, t.Description, t.CreatedBy)
		})
		if err != nil && !db.IsUniqueViolation(err) {
			return err
		}
	}
	return nil
}

// SpaceOfTeam is a team's space, for the team's page.
func (s *Service) SpaceOfTeam(ctx context.Context, actor Actor, teamID int64) (Space, error) {
	q := store.New(s.pool)
	row, err := q.SpaceOfTeam(ctx, &teamID)
	if db.NotFound(err) {
		return Space{}, fault.NotFound
	}
	if err != nil {
		return Space{}, err
	}
	return s.Get(ctx, actor, row.ID)
}

// SpaceEdit is what owners change in a space's settings.
type SpaceEdit struct {
	Title        string `json:"title" maxLength:"100"`
	Description  string `json:"description,omitempty" maxLength:"1000"`
	Nav          []Link `json:"nav,omitempty" maxItems:"50"`
	PageApproval bool   `json:"pageApproval,omitempty"`
	MembersShare bool   `json:"membersShare,omitempty"`
	// Comments and Moderation: "" keeps the space's (comments.go).
	Comments   string `json:"comments,omitempty" enum:"off,members,readers"`
	Moderation string `json:"moderation,omitempty" enum:"default,on,off"`
	IsHub      bool   `json:"isHub,omitempty"`
	// HubID joins a hub (0: none). One must be able to read the hub.
	HubID int64 `json:"hubId,omitempty"`
}

// Update changes a space's settings (full control).
func (s *Service) Update(ctx context.Context, actor Actor, id int64, e SpaceEdit) (Space, error) {
	title, desc, err := cleanSpace(e.Title, e.Description)
	if err != nil {
		return Space{}, err
	}
	nav, err := cleanLinks(e.Nav)
	if err != nil {
		return Space{}, err
	}
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, id)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(), acl.Full); err != nil {
			return err
		}
		var hub *int64
		if e.HubID != 0 {
			if e.IsHub || e.HubID == id {
				return fault.Invalid("space_hub", "A hub cannot join a hub")
			}
			// The hub it is in already may be one this manager cannot read.
			if a.space.HubID == nil || *a.space.HubID != e.HubID {
				h, err := s.open(ctx, q, actor, e.HubID)
				if err != nil || h.at() < acl.Read || !h.space.IsHub {
					return fault.Invalid("space_hub", "No such hub")
				}
			}
			hub = &e.HubID
		}
		if !e.IsHub && a.space.IsHub {
			// Spaces that joined it leave it.
			joined, err := q.HubSpaces(ctx, &id)
			if err != nil {
				return err
			}
			for _, j := range joined {
				if err := q.UpdateSpace(ctx, store.UpdateSpaceParams{ID: j.ID, Title: j.Title, Description: j.Description, Nav: j.Nav,
					PageApproval: j.PageApproval, IsHub: j.IsHub, HubID: nil, MembersShare: j.MembersShare,
					Comments: j.Comments, Moderation: j.Moderation}); err != nil {
					return err
				}
			}
		}
		raw, _ := json.Marshal(nav)
		comments, moderation := a.space.Comments, a.space.Moderation
		if e.Comments != "" {
			comments = e.Comments
		}
		if e.Moderation != "" {
			moderation = e.Moderation
		}
		return q.UpdateSpace(ctx, store.UpdateSpaceParams{ID: id, Title: title, Description: desc, Nav: raw, PageApproval: e.PageApproval,
			IsHub: e.IsHub, HubID: hub, MembersShare: e.MembersShare, Comments: comments, Moderation: moderation})
	})
	if err != nil {
		return Space{}, err
	}
	// The libraries' rights in Files follow the sharing switch and title.
	s.files.Invalidate()
	return s.Get(ctx, actor, id)
}

// ErrSpaceHeld: the space is under an admin's legal hold (O7).
var ErrSpaceHeld = fault.New(409, "legal_hold", "Your organisation keeps this space: it cannot be deleted")

// Delete removes a communication space (full control). A team's space goes
// with its team. Its libraries' files are removed by the sweep job.
func (s *Service) Delete(ctx context.Context, actor Actor, id int64) error {
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, id)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(), acl.Full); err != nil {
			return err
		}
		if a.space.TeamID != nil {
			return fault.Conflict("team_space", "A team's space is deleted with its team")
		}
		if held, err := q.SpaceHeld(ctx, id); err != nil || held {
			if err != nil {
				return err
			}
			return ErrSpaceHeld
		}
		if err := s.librariesDeletable(ctx, q, id, actor.ID); err != nil {
			return err
		}
		if err := q.DeleteSpacePublicLinks(ctx, id); err != nil {
			return err
		}
		return q.DeleteSpace(ctx, id)
	})
	if err == nil {
		s.files.Invalidate()
		s.sweepSoon(ctx)
		s.changed(ctx, Change{SpaceID: id, Gone: true})
	}
	return err
}

// Hubs lists the hubs one can read, for joining one.
func (s *Service) Hubs(ctx context.Context, actor Actor) ([]Space, error) {
	all, err := s.Mine(ctx, actor)
	if err != nil {
		return nil, err
	}
	out := []Space{}
	for _, x := range all {
		if x.IsHub {
			out = append(out, x)
		}
	}
	return out, nil
}

// Contents is what a space holds, for its Space contents screen.
type Contents struct {
	Libraries []Library  `json:"libraries"`
	Lists     []ListInfo `json:"lists"`
	Pages     []PageInfo `json:"pages"`
}

// Contents lists a space's libraries, lists and pages one may read.
func (s *Service) Contents(ctx context.Context, actor Actor, id int64) (Contents, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, id)
	if err != nil {
		return Contents{}, err
	}
	out := Contents{Libraries: []Library{}, Lists: []ListInfo{}, Pages: []PageInfo{}}
	libs, err := q.ListLibraries(ctx, id)
	if err != nil {
		return Contents{}, err
	}
	for _, l := range libs {
		if lv := a.at(l.ScopeID); lv >= acl.Read {
			out.Libraries = append(out.Libraries, libraryOut(l, lv))
		}
	}
	lists, err := q.SpaceTables(ctx, &id)
	if err != nil {
		return Contents{}, err
	}
	for _, l := range lists {
		if lv := a.at(l.ScopeID); lv >= acl.Read {
			out.Lists = append(out.Lists, listInfo(tables.Out(l, lv)))
		}
	}
	if out.Pages, err = s.pages(ctx, q, a, ""); err != nil {
		return Contents{}, err
	}
	return out, nil
}

// ---------------------------------------------------------------- helpers --

func cleanSpace(title, desc string) (string, string, error) {
	title, desc = strings.TrimSpace(title), strings.TrimSpace(desc)
	if title == "" || len([]rune(title)) > 100 {
		return "", "", fault.Invalid("space_title", "Use 1 to 100 characters")
	}
	if len([]rune(desc)) > 1000 {
		return "", "", fault.Invalid("space_description", "Use at most 1000 characters")
	}
	return title, desc, nil
}

// cleanLinks checks a navigation or links block: a title, and an address
// that is a path on Hearth ("/files") or an http(s) URL; never javascript:
// or data:.
func cleanLinks(in []Link) ([]Link, error) {
	out := make([]Link, 0, len(in))
	for _, l := range in {
		l.Title, l.URL = strings.TrimSpace(l.Title), strings.TrimSpace(l.URL)
		if l.Title == "" || !safeURL(l.URL) {
			return nil, fault.Invalid("link", "Each link needs a title and an http(s) address or a path on Hearth")
		}
		out = append(out, l)
	}
	return out, nil
}

func safeURL(raw string) bool {
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// slugOf makes an address from a title: lower case ASCII letters and
// digits joined by dashes ("Équipe Café" -> "equipe-cafe"); "space" for a
// title with none.
func slugOf(title string, max int) string {
	if t := slugify(title, max); t != "" {
		return t
	}
	return "space"
}

// slugify is slugOf without the fallback ("" for "!!!").
func slugify(title string, max int) string {
	t := norm.NFD.String(strings.ToLower(title))
	t = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, t)
	t = strings.Trim(nonSlug.ReplaceAllString(t, "-"), "-")
	if len(t) > max {
		t = strings.TrimRight(t[:max], "-")
	}
	return t
}

// freeSlug is the first free address for a title: "marketing",
// "marketing-2"...
func freeSlug(ctx context.Context, q *store.Queries, title string) (string, error) {
	base := slugOf(title, 50)
	for i := 1; ; i++ {
		slug := base
		if i > 1 {
			slug = base + "-" + strconv.Itoa(i)
		}
		taken, err := q.SlugTaken(ctx, slug)
		if err != nil || !taken {
			return slug, err
		}
	}
}

// MemberList is who is in a space: the people (each grant to a group or
// team opened into its members, each person once with their strongest
// role), and the grants themselves, which say how they are in.
type MemberList struct {
	People []acl.ScopeMember `json:"people"`
	Grants []acl.Grant       `json:"members"`
}

// Members is who is in a space (its own scope), strongest first: the one
// place that says who is in, shown to everyone in it. Restricted
// libraries, lists and pages keep lists of their own, which only their
// managers see (Permissions).
func (s *Service) Members(ctx context.Context, actor Actor, id int64) (MemberList, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, id)
	if err != nil {
		return MemberList{}, err
	}
	if err := acl.Need(a.at(), acl.Read); err != nil {
		return MemberList{}, err
	}
	grants, err := acl.Grants(ctx, q, a.space.ScopeID)
	if err != nil {
		return MemberList{}, err
	}
	people, err := acl.People(ctx, q, a.space.ScopeID)
	return MemberList{People: people, Grants: grants}, err
}

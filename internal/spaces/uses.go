package spaces

import (
	"context"
	"strings"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables"
)

// Uses: a space made ready for what people actually do with one
// (docs/plans/spaces-collectives.md, "Everyday uses"): a family, a club,
// a project, a class. A use makes the lists and wiki pages that use
// needs and a home page that is the group's front door: what is new,
// what is coming up, what is open, the latest files. Light on purpose:
// a few lists of the existing kinds, a few short pages, no workflow.

// useList is a list a use makes, from a table template.
type useList struct{ title, template string }

// useWiki is a wiki page a use makes: a short outline, never filler.
type useWiki struct{ title, text string }

// use is what one use makes: its lists (the first of kind events is
// "Coming up" on the home page, the first of kind tasks "To do") and
// wiki pages.
type use struct {
	lists []useList
	wiki  []useWiki
}

var uses = map[string]use{
	"family": {
		lists: []useList{{"Plans", "events"}, {"Chores", "tasks"}, {"Shopping", "tasks"}},
		wiki: []useWiki{
			{"House info", "## Wi-Fi\n\n## Bins\n\nWhich day each bin goes out.\n\n## Who to call\n\n- Plumber: \n- Electrician: \n"},
			{"Recipes", "Add one page per recipe under this one.\n"},
		},
	},
	"club": {
		lists: []useList{{"Events", "events"}, {"To do", "tasks"}, {"Members", "contacts"}},
		wiki: []useWiki{
			{"How we run the club", "## Meetings\n\n## Money\n\n## Who does what\n\n| Role | Who |\n| --- | --- |\n| Chair |  |\n| Treasurer |  |\n"},
			{"New members", "## Welcome\n\n## First steps\n\n1. \n"},
		},
	},
	"project": {
		lists: []useList{{"Milestones", "events"}, {"Tasks", "tasks"}, {"Risks and issues", "issues"}},
		wiki: []useWiki{
			{"Brief", builtIn["project"]},
			{"Decisions", "One page per decision under this one (New subpage, template Decision).\n"},
		},
	},
	"class": {
		lists: []useList{{"Timetable", "events"}, {"Assignments", "tasks"}, {"Reading list", "links"}},
		wiki: []useWiki{
			{"Course outline", "## Aims\n\n## Weeks\n\n1. \n\n## Assessment\n"},
			{"Class rules", "## In class\n\n## Homework\n"},
		},
	},
}

// isUse says whether a template name is one of the uses.
func isUse(name string) bool { _, ok := uses[name]; return ok }

// useOrder is the order the uses are offered in.
var useOrder = []string{"club", "family", "project", "class"}

// UsePart is one thing a use puts in a space: a list or a wiki page. For
// one that is there Title is its name now, which people may have changed.
type UsePart struct {
	Kind  string `json:"kind" enum:"list,page"`
	Title string `json:"title"`
}

// UsePlan is a use beside what the space has: what is there already and
// what setting it up would add. SetUp: the space was set up for it.
type UsePlan struct {
	Use     string    `json:"use" enum:"family,club,project,class"`
	SetUp   bool      `json:"setUp"`
	Present []UsePart `json:"present"`
	Missing []UsePart `json:"missing"`
}

// SetUpPlan is what a manager sees before setting a space up.
type SetUpPlan struct {
	Uses []UsePlan `json:"uses"`
	// HomeEdited: a person changed the home page since a template wrote it.
	HomeEdited bool `json:"homeEdited"`
}

// found is what of the uses a space holds: every part's list or page, by
// use, kind and the part's own title.
type found struct {
	ids   map[usePartKey]int64
	names map[usePartKey]string
	// recorded: the uses the space was set up for.
	recorded map[string]bool
}

type usePartKey struct{ use, kind, part string }

// findUses looks for every use's lists and pages in a space: those
// recorded as made for it, whatever they are called now, else (spaces set
// up before that was recorded, or a list a person made alike) one with
// the part's own name and kind. One in the trash or deleted is not there.
func (s *Service) findUses(ctx context.Context, q *store.Queries, space store.Space) (found, error) {
	f := found{ids: map[usePartKey]int64{}, names: map[usePartKey]string{}, recorded: map[string]bool{}}
	if isUse(space.Template) {
		f.recorded[space.Template] = true
	}
	parts, err := q.SpaceUseParts(ctx, space.ID)
	if err != nil {
		return f, err
	}
	lists, err := q.SpaceTables(ctx, &space.ID)
	if err != nil {
		return f, err
	}
	pages, err := q.ListPages(ctx, store.ListPagesParams{SpaceID: space.ID, Kind: "wiki"})
	if err != nil {
		return f, err
	}
	made := map[usePartKey]int64{}
	for _, p := range parts {
		if isUse(p.Use) {
			f.recorded[p.Use] = true
			made[usePartKey{p.Use, p.Kind, p.Part}] = p.TargetID
		}
	}
	for name, u := range uses {
		for _, l := range u.lists {
			k := usePartKey{name, "list", l.title}
			for _, t := range lists {
				if t.ID == made[k] || (f.ids[k] == 0 && t.Template == l.template && strings.EqualFold(t.Title, l.title)) {
					f.ids[k], f.names[k] = t.ID, t.Title
				}
				if t.ID == made[k] {
					break
				}
			}
		}
		for _, w := range u.wiki {
			k := usePartKey{name, "page", w.title}
			for _, p := range pages {
				if p.ID == made[k] || (f.ids[k] == 0 && !p.IsTemplate && strings.EqualFold(p.Title, w.title)) {
					f.ids[k], f.names[k] = p.ID, p.Title
				}
				if p.ID == made[k] {
					break
				}
			}
		}
	}
	return f, nil
}

// plan is one use as found in a space.
func (f found) plan(name string) UsePlan {
	p := UsePlan{Use: name, Present: []UsePart{}, Missing: []UsePart{}}
	add := func(kind, title string) {
		k := usePartKey{name, kind, title}
		if f.ids[k] != 0 {
			p.Present = append(p.Present, UsePart{Kind: kind, Title: f.names[k]})
		} else {
			p.Missing = append(p.Missing, UsePart{Kind: kind, Title: title})
		}
	}
	for _, l := range uses[name].lists {
		add("list", l.title)
	}
	for _, w := range uses[name].wiki {
		add("page", w.title)
	}
	p.SetUp = f.recorded[name] || len(p.Missing) == 0
	return p
}

// homeEdited says whether a person changed a space's home page since a
// template or SetUp wrote it. Homes written before that was recorded are
// known by being made with their space, or by SetUp's own comment.
func homeEdited(ctx context.Context, q *store.Queries, space store.Space, home store.SpacePage) (bool, error) {
	if home.Minor != 0 {
		return true, nil
	}
	parts, err := q.SpaceUseParts(ctx, space.ID)
	if err != nil {
		return false, err
	}
	for _, p := range parts {
		if p.Kind == "home" && p.TargetID == home.ID && p.Major == home.Major {
			return false, nil
		}
	}
	if home.Major == 1 && home.CreatedAt.Equal(space.CreatedAt) {
		return false, nil
	}
	v, err := q.PageVersions(ctx, home.ID)
	if err != nil {
		return false, err
	}
	setUp := len(v) > 1 && strings.HasPrefix(v[1].Comment, setUpComment) && v[1].CreatedAt.Equal(v[0].CreatedAt)
	return !setUp, nil
}

// setUpComment begins the version SetUp saves before publishing it.
const setUpComment = "Set up for "

// SetUpPlan is what each use would add to a space (full control).
func (s *Service) SetUpPlan(ctx context.Context, actor Actor, spaceID int64) (SetUpPlan, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return SetUpPlan{}, err
	}
	if err := acl.Need(a.at(), acl.Full); err != nil {
		return SetUpPlan{}, err
	}
	f, err := s.findUses(ctx, q, a.space)
	if err != nil {
		return SetUpPlan{}, err
	}
	out := SetUpPlan{Uses: make([]UsePlan, len(useOrder))}
	for i, name := range useOrder {
		out.Uses[i] = f.plan(name)
	}
	if a.space.HomePageID == nil {
		return out, nil
	}
	home, err := q.GetPage(ctx, store.GetPageParams{ID: *a.space.HomePageID, SpaceID: spaceID})
	if db.NotFound(err) {
		return out, nil
	}
	if err != nil {
		return SetUpPlan{}, err
	}
	out.HomeEdited, err = homeEdited(ctx, q, a.space, home)
	return out, err
}

// applyUse makes the lists and wiki pages of a use a space does not have
// yet (findUses), leaving those it has as they are, and returns the home
// page's blocks for it (no permission check: callers have made theirs).
// lib is the space's Documents library (0: none).
func (s *Service) applyUse(ctx context.Context, q *store.Queries, space store.Space, name string, lib int64, by *int64) ([]Block, error) {
	u := uses[name]
	have, err := s.findUses(ctx, q, space)
	if err != nil {
		return nil, err
	}
	record := func(kind, part string, id int64) error {
		return q.SetSpaceUsePart(ctx, store.SetSpaceUsePartParams{SpaceID: space.ID, Use: name, Kind: kind, Part: part, TargetID: id})
	}
	var coming, todo int64
	for _, l := range u.lists {
		id := have.ids[usePartKey{name, "list", l.title}]
		if id == 0 {
			t, err := s.tables.Make(ctx, q, tables.Home{SpaceID: &space.ID}, tables.TableEdit{Title: l.title, Template: l.template})
			if err != nil {
				return nil, err
			}
			id = t.ID
		}
		if err := record("list", l.title, id); err != nil {
			return nil, err
		}
		switch {
		case l.template == "events" && coming == 0:
			coming = id
		case l.template == "tasks" && todo == 0:
			todo = id
		}
	}
	for _, w := range u.wiki {
		id := have.ids[usePartKey{name, "page", w.title}]
		if id == 0 {
			p, err := s.makePage(ctx, q, space, "wiki", w.title, 0, wikiText(w.text), by, look{})
			if err != nil {
				return nil, err
			}
			if _, err := s.publish(ctx, q, p, by, ""); err != nil {
				return nil, err
			}
			id = p.ID
		}
		if err := record("page", w.title, id); err != nil {
			return nil, err
		}
	}
	welcome := "## " + space.Title
	if space.Description != "" {
		welcome += "\n\n" + space.Description
	}
	links := []Link{{Title: "Wiki", URL: "/spaces/" + space.Slug + "/wiki"}}
	if lib != 0 {
		links = append(links, Link{Title: "Files", URL: "/spaces/" + space.Slug + "/libraries/" + itoa(lib)})
	}
	blocks := []Block{
		{ID: "welcome", Kind: "text", Span: 2, Text: welcome},
		{ID: "links", Kind: "links", Span: 1, Title: "Quick links", Links: links},
		{ID: "news", Kind: "news", Span: 3, Title: "What's new", Scope: "space", Limit: 4},
	}
	if coming != 0 {
		blocks = append(blocks, Block{ID: "coming", Kind: "list", Span: 2, Title: "Coming up", ListID: coming, Limit: 5})
	}
	if todo != 0 {
		blocks = append(blocks, Block{ID: "todo", Kind: "list", Span: 1, Title: "To do", ListID: todo, Limit: 6})
	}
	if lib != 0 {
		blocks = append(blocks, Block{ID: "files", Kind: "library", Span: 3, Title: "Latest files", LibraryID: lib, Limit: 6})
	}
	return blocks, nil
}

// SetUp makes an existing space ready for a use (full control): the lists
// and wiki pages of it that are not there yet, and, only when asked for
// (replaceHome), its home page: a new published version of the home page,
// the one before staying in its history, or a new home page. Running it
// again adds nothing a second time. Team spaces start as a plain team
// space; this is how a team says what it is for.
func (s *Service) SetUp(ctx context.Context, actor Actor, spaceID int64, name string, replaceHome bool) (Space, error) {
	if !isUse(name) {
		return Space{}, fault.Invalid("space_use", "Unknown use")
	}
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(), acl.Full); err != nil {
			return err
		}
		// Two at once (a second press, another manager) would each find the
		// lists missing: the second waits and then finds the first's.
		if _, err := q.LockSpaceSetUp(ctx, spaceID); err != nil {
			return err
		}
		if a.space, err = q.GetSpace(ctx, spaceID); err != nil {
			return err
		}
		lib := int64(0)
		if libs, err := q.ListLibraries(ctx, spaceID); err == nil && len(libs) > 0 {
			lib = libs[0].ID
		} else if err != nil {
			return err
		}
		blocks, err := s.applyUse(ctx, q, a.space, name, lib, &actor.ID)
		if err != nil || !replaceHome {
			return err
		}
		return s.setUpHome(ctx, q, a, name, Content{Blocks: blocks})
	})
	if err != nil {
		return Space{}, err
	}
	s.changed(ctx, Change{SpaceID: spaceID})
	return s.Get(ctx, actor, spaceID)
}

// setUpHome publishes c as a space's home page.
func (s *Service) setUpHome(ctx context.Context, q *store.Queries, a access, name string, c Content) error {
	by := &a.actor.ID
	if a.space.HomePageID != nil {
		// A publish or vote may be changing the home page's version.
		// Take its lock before reading the draft we will replace.
		var home store.SpacePage
		_, err := q.LockApprovalPage(ctx, store.LockApprovalPageParams{ID: *a.space.HomePageID, SpaceID: a.space.ID})
		if err == nil {
			home, err = q.GetPage(ctx, store.GetPageParams{ID: *a.space.HomePageID, SpaceID: a.space.ID})
		}
		if err == nil {
			r, err := s.saveDraft(ctx, q, a, home, home.Title, nil, c, setUpComment+name)
			if err != nil {
				return err
			}
			if r, err = s.publish(ctx, q, r, by, ""); err != nil {
				return err
			}
			return recordHome(ctx, q, name, r)
		}
		if !db.NotFound(err) {
			return err
		}
	}
	page, err := s.makePage(ctx, q, a.space, "page", "Home", 0, c, by, look{})
	if err != nil {
		return err
	}
	if page, err = s.publish(ctx, q, page, by, ""); err != nil {
		return err
	}
	if err := recordHome(ctx, q, name, page); err != nil {
		return err
	}
	return q.SetSpaceHome(ctx, store.SetSpaceHomeParams{ID: a.space.ID, HomePageID: &page.ID})
}

// recordHome keeps which version of a home page a template wrote, so a
// person's later change is told apart from it (homeEdited).
func recordHome(ctx context.Context, q *store.Queries, template string, home store.SpacePage) error {
	return q.SetSpaceUsePart(ctx, store.SetSpaceUsePartParams{SpaceID: home.SpaceID, Use: template, Kind: "home", Part: "home", TargetID: home.ID, Major: home.Major})
}

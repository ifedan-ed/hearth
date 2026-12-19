package spaces

import (
	"context"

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

// applyUse makes a use's lists and wiki pages in a space and returns the
// home page's blocks for it (no permission check: callers have made
// theirs). lib is the space's Documents library (0: none).
func (s *Service) applyUse(ctx context.Context, q *store.Queries, space store.Space, name string, lib int64, by *int64) ([]Block, error) {
	u := uses[name]
	var coming, todo int64
	for _, l := range u.lists {
		t, err := s.tables.Make(ctx, q, tables.Home{SpaceID: &space.ID}, tables.TableEdit{Title: l.title, Template: l.template})
		if err != nil {
			return nil, err
		}
		switch {
		case l.template == "events" && coming == 0:
			coming = t.ID
		case l.template == "tasks" && todo == 0:
			todo = t.ID
		}
	}
	for _, w := range u.wiki {
		p, err := s.makePage(ctx, q, space, "wiki", w.title, 0, wikiText(w.text), by, look{})
		if err != nil {
			return nil, err
		}
		if _, err := s.publish(ctx, q, p, by, ""); err != nil {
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

// SetUp makes an existing space ready for a use (full control): the
// use's lists and wiki pages, and its home page (a new published
// version of the home page, or a new home page). Team spaces start as
// a plain team space; this is how a team says what it is for.
func (s *Service) SetUp(ctx context.Context, actor Actor, spaceID int64, name string) (Space, error) {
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
		lib := int64(0)
		if libs, err := q.ListLibraries(ctx, spaceID); err == nil && len(libs) > 0 {
			lib = libs[0].ID
		} else if err != nil {
			return err
		}
		blocks, err := s.applyUse(ctx, q, a.space, name, lib, &actor.ID)
		if err != nil {
			return err
		}
		c := Content{Blocks: blocks}
		if a.space.HomePageID != nil {
			// A publish or vote may be changing the home page's version.
			// Take its lock before reading the draft we will replace.
			var home store.SpacePage
			_, err := q.LockApprovalPage(ctx, store.LockApprovalPageParams{ID: *a.space.HomePageID, SpaceID: spaceID})
			if err == nil {
				home, err = q.GetPage(ctx, store.GetPageParams{ID: *a.space.HomePageID, SpaceID: spaceID})
			}
			if err == nil {
				r, err := s.saveDraft(ctx, q, a, home, home.Title, 0, c, "Set up for "+name)
				if err != nil {
					return err
				}
				_, err = s.publish(ctx, q, r, &actor.ID, "")
				return err
			}
			if !db.NotFound(err) {
				return err
			}
		}
		page, err := s.makePage(ctx, q, a.space, "page", "Home", 0, c, &actor.ID, look{})
		if err != nil {
			return err
		}
		if _, err := s.publish(ctx, q, page, &actor.ID, ""); err != nil {
			return err
		}
		return q.SetSpaceHome(ctx, store.SetSpaceHomeParams{ID: spaceID, HomePageID: &page.ID})
	})
	if err != nil {
		return Space{}, err
	}
	s.changed(ctx, Change{SpaceID: spaceID})
	return s.Get(ctx, actor, spaceID)
}

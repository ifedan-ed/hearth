package literature

// References collections for the Copilot: the folders of a library, as
// Zotero has them. The person names a collection as they would say it:
// its name, or a path of names from the library down ("Heart/Echo",
// "Cardiology/Echo"), matched without regard to case. A name that fits
// more than one collection is never guessed: the model is given the
// paths and asks the person. A name that fits none is never made on its
// own: create_collection is a separate, confirmed action the model uses
// only when the person asked for a new collection.
//
// Everything goes through references.Service as the person: libraries
// they may read are listed and searched (NeedRead), and records are put
// in or taken out of a collection, or a collection made, only where they
// may edit (NeedEdit), so a team's library shared read-only refuses.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	"hearth/internal/references"
)

// maxRecords is how many records one add or remove names (the proposal
// lists each).
const maxRecords = 100

// refsAccess is the permission check every References tool declares.
func refsAccess(need string) tool.Access {
	return tool.Access{Area: "references", Check: "references.Service as the person: " + need}
}

// shelf is one library the person can read, with its collections and
// each collection's path of names from the top (the library's own name
// first).
type shelf struct {
	lib   references.Library
	grant references.Grant
	colls []references.Collection
	path  map[int64][]string
}

// place is one collection found by name: its library and its path.
type place struct {
	shelf *shelf
	coll  references.Collection
}

// Path is the collection's path as the person reads it ("My library/Heart/Echo").
func (p place) Path() string { return strings.Join(p.shelf.path[p.coll.ID], "/") }

// name is where a save goes as the person reads it: the collection's
// path, or the library's name when no collection was named.
func (p place) name() string {
	if p.coll.ID == 0 {
		return p.shelf.lib.Name
	}
	return p.Path()
}

// link is the collection's page in References.
func (p place) link() string {
	return "/references/" + strconv.FormatInt(p.shelf.lib.ID, 10) + "/c/" + strconv.FormatInt(p.coll.ID, 10)
}

// shelves are the person's libraries (only the one named library, when
// given) with their collections. Reading needs only the read right.
func (m module) shelves(ctx context.Context, a references.Actor, library string) ([]*shelf, error) {
	libs, err := m.References.Libraries(ctx, a)
	if err != nil {
		return nil, err
	}
	if library != "" {
		libs = slices.DeleteFunc(libs, func(l references.Library) bool { return !strings.EqualFold(l.Name, library) })
		if len(libs) == 0 {
			return nil, tool.Refuse("no library called " + strconv.Quote(library))
		}
	}
	out := make([]*shelf, 0, len(libs))
	for _, l := range libs {
		g, err := m.References.Authorize(ctx, a, references.Target{Kind: references.OnLibrary, ID: l.ID}, references.NeedRead)
		if err != nil {
			return nil, err
		}
		colls, err := m.References.Collections(ctx, g)
		if err != nil {
			return nil, err
		}
		out = append(out, &shelf{lib: l, grant: g, colls: colls, path: paths(l.Name, colls)})
	}
	return out, nil
}

// paths are each collection's names from the library down. The store
// refuses cycles; a broken parent ends the path where it breaks.
func paths(library string, colls []references.Collection) map[int64][]string {
	byID := make(map[int64]references.Collection, len(colls))
	for _, c := range colls {
		byID[c.ID] = c
	}
	out := make(map[int64][]string, len(colls))
	for _, c := range colls {
		names := []string{c.Name}
		for p, ok := byID[c.Parent]; ok && len(names) <= len(colls); p, ok = byID[p.Parent] {
			names = append(names, p.Name)
		}
		names = append(names, library)
		slices.Reverse(names)
		out[c.ID] = names
	}
	return out
}

// find is every collection a name, path or id fits: the path's names
// must be the last ones of the collection's path (so "Echo" fits every
// Echo, "Heart/Echo" only the one under Heart, and a library's name may
// start it), each matched without regard to case.
func find(shelves []*shelf, name string) []place {
	var want []string
	for _, s := range strings.Split(name, "/") {
		if s = strings.Join(strings.Fields(s), " "); s != "" {
			want = append(want, s)
		}
	}
	id, _ := strconv.ParseInt(name, 10, 64)
	var out []place
	for _, sh := range shelves {
		for _, c := range sh.colls {
			full := sh.path[c.ID]
			fits := len(want) > 0 && len(want) <= len(full)
			for i := 0; fits && i < len(want); i++ {
				fits = strings.EqualFold(want[i], full[len(full)-len(want)+i])
			}
			if fits || c.ID == id {
				out = append(out, place{shelf: sh, coll: c})
			}
		}
	}
	return out
}

// collection is the one collection the call's "collection" argument
// names (in its "library" when given), checked for need. None, or more
// than one, is a refusal that tells the model what to ask the person.
func (m module) collection(ctx context.Context, c *tool.Call, need references.Need) (place, references.Grant, error) {
	name := c.Args.Str("collection")
	if name == "" {
		return place{}, references.Grant{}, tool.Refuse("collection is empty")
	}
	a := actor(c.Person)
	shelves, err := m.shelves(ctx, a, c.Args.Str("library"))
	if err != nil {
		return place{}, references.Grant{}, err
	}
	found := find(shelves, name)
	switch len(found) {
	case 0:
		return place{}, references.Grant{}, tool.Refuse(noSuch(shelves, name))
	case 1:
	default:
		ps := make([]string, len(found))
		for i, p := range found {
			ps[i] = p.Path()
		}
		return place{}, references.Grant{}, tool.Refuse(fmt.Sprintf("%q fits %d collections: %s. Ask the person which one, then name it by its path.",
			name, len(found), strings.Join(ps, "; ")))
	}
	p := found[0]
	g, err := m.References.Authorize(ctx, a, references.Target{Kind: references.OnCollection, ID: p.coll.ID}, need)
	if errors.Is(err, references.ErrForbidden) {
		return place{}, references.Grant{}, tool.Refuse("you may only read " + p.shelf.lib.Name + ", not change it")
	}
	return p, g, err
}

// noSuch is the refusal for a name no collection fits: the collections
// there are (the first 30), and when a new one may be made.
func noSuch(shelves []*shelf, name string) string {
	var ps []string
	for _, sh := range shelves {
		for _, c := range sh.colls {
			ps = append(ps, strings.Join(sh.path[c.ID], "/"))
		}
	}
	msg := "no collection called " + strconv.Quote(name) + ". "
	switch {
	case len(ps) == 0:
		msg += "There are no collections. "
	case len(ps) > 30:
		msg += "Some there are: " + strings.Join(ps[:30], "; ") + ". "
	default:
		msg += "The collections: " + strings.Join(ps, "; ") + ". "
	}
	return msg + "Ask the person which they meant; make one (create_collection) only if they asked for a new collection."
}

// listCollections lists the person's libraries and their collection
// trees, with the ids and counts the other tools and the person use.
func (m module) listCollections() *tool.Tool {
	return &tool.Tool{
		Name:        "list_reference_collections",
		Areas:       tool.Areas{tool.AreaFiles: tool.Never},
		Title:       "List References collections",
		Description: "List the person's References libraries and their collections (folders), with ids and record counts.",
		Params:      `{"type":"object","properties":{"library":{"type":"string"}}}`,
		Access:      refsAccess("the libraries they may read"),
		Parallel:    true, Needs: func() bool { return m.References != nil },
		Timeout: 15 * time.Second, MaxResult: 12000,
		Label: func(tool.Args) string { return "Listing References collections" },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			shelves, err := m.shelves(ctx, actor(c.Person), c.Args.Str("library"))
			if err != nil {
				return tool.Result{}, err
			}
			var b strings.Builder
			n := 0
			for _, sh := range shelves {
				right := "may edit"
				if sh.lib.Can == "read" {
					right = "read only"
				}
				fmt.Fprintf(&b, "%s (%s; %s):\n", sh.lib.Name, right, tool.Count(int(sh.lib.Items), "record"))
				if len(sh.colls) == 0 {
					b.WriteString("  no collections\n")
				}
				writeTree(&b, sh.colls, 0, 1)
				n += len(sh.colls)
			}
			b.WriteString("(Counts are the records directly in each collection.)")
			return tool.Result{Text: b.String(), Note: tool.Count(n, "collection")}, nil
		},
	}
}

// writeTree writes the collections under parent, indented by depth,
// each with its id and count (colls come by name, so each level is).
func writeTree(b *strings.Builder, colls []references.Collection, parent int64, depth int) {
	for _, c := range colls {
		if c.Parent == parent {
			fmt.Fprintf(b, "%s%s (id %d, %d)\n", strings.Repeat("  ", depth), c.Name, c.ID, c.Items)
			writeTree(b, colls, c.ID, depth+1)
		}
	}
}

// recordIDs are the "records" argument's record numbers, each once
// (numbers or numbers written as text).
func recordIDs(a tool.Args) []int64 {
	list, _ := a["records"].([]any)
	var out []int64
	for _, v := range list {
		id := tool.Args{"x": v}.Num("x")
		if id > 0 && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// membership is add_to_collection (add) or remove_from_collection:
// records already in the library, put in or taken out of one of its
// collections; the records themselves stay as they are.
func (m module) membership(add bool) *tool.Tool {
	name, title, desc, verb, prep := "remove_from_collection", "Remove from a collection", "Take records out of a References collection (they stay in the library).", "Removing", "from "
	if add {
		name, title, desc, verb, prep = "add_to_collection", "Add to a collection", "Put records already in References into a collection.", "Adding", "to "
	}
	return &tool.Tool{
		Name:        name,
		Areas:       tool.Areas{tool.AreaFiles: tool.Never},
		Title:       title,
		Kind:        tool.Action,
		Description: desc + " records: record numbers from search_references; collection: name or path.",
		Params: `{"type":"object","properties":{"records":{"type":"array","items":{"type":"integer"},"maxItems":100},` +
			`"collection":{"type":"string"},"library":{"type":"string"}},"required":["records","collection"]}`,
		Access:  refsAccess("edit right in the collection's library"),
		Needs:   func() bool { return m.References != nil },
		Timeout: 15 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string {
			return verb + " " + tool.Count(len(recordIDs(a)), "record") + " " + prep + a.Str("collection")
		},
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			p, _, rows, err := m.moving(ctx, c, add)
			if err != nil {
				return tool.Proposal{}, err
			}
			lines := make([]string, len(rows))
			for i, r := range rows {
				lines[i] = strings.Join(tool.NonEmpty(r.Title, r.Authors, yearOf(r.Year)), " · ")
			}
			summary := "Add " + tool.Count(len(rows), "record") + " to " + p.coll.Name
			if !add {
				summary = "Remove " + tool.Count(len(rows), "record") + " from " + p.coll.Name
			}
			return tool.Proposal{Summary: summary, Fields: []tool.ActionField{
				{Label: "Collection", Value: p.Path()}, {Label: tool.Count(len(rows), "record"), Value: strings.Join(lines, "\n")}}}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			p, g, rows, err := m.moving(ctx, c, add)
			if err != nil {
				return tool.Result{}, err
			}
			ids := make([]int64, len(rows))
			for i, r := range rows {
				ids[i] = r.ID
			}
			batch, did := references.Batch{IDs: ids, RemoveFrom: p.coll.ID}, "taken out of"
			if add {
				batch, did = references.Batch{IDs: ids, AddTo: p.coll.ID}, "put in"
			}
			if err := m.References.Apply(ctx, g, batch); err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: %s %s %s.", tool.Count(len(ids), "record"), did, p.Path()),
				Note: tool.Count(len(ids), "record"), Link: p.link()}, nil
		},
	}
}

// moving checks an add or remove as the person: the collection (edit
// right), and the records, which must be in its library; for an add,
// those already in the collection are left out, for a remove those not
// in it, and nothing left to do is a refusal.
func (m module) moving(ctx context.Context, c *tool.Call, add bool) (place, references.Grant, []references.Row, error) {
	ids := recordIDs(c.Args)
	switch {
	case len(ids) == 0:
		return place{}, references.Grant{}, nil, tool.Refuse("records names no record")
	case len(ids) > maxRecords:
		return place{}, references.Grant{}, nil, tool.Refuse(fmt.Sprintf("at most %d records at once", maxRecords))
	}
	p, g, err := m.collection(ctx, c, references.NeedEdit)
	if err != nil {
		return place{}, g, nil, err
	}
	rows, err := m.References.Rows(ctx, g, ids)
	if err != nil {
		return place{}, g, nil, err
	}
	if len(rows) < len(ids) {
		var missing []string
		for _, id := range ids {
			if !slices.ContainsFunc(rows, func(r references.Row) bool { return r.ID == id }) {
				missing = append(missing, strconv.FormatInt(id, 10))
			}
		}
		return place{}, g, nil, tool.Refuse("not in " + p.shelf.lib.Name + ": record " + strings.Join(missing, ", "))
	}
	in, err := m.References.List(ctx, g, references.ListQuery{Collections: []int64{p.coll.ID}})
	if err != nil {
		return place{}, g, nil, err
	}
	rows = slices.DeleteFunc(rows, func(r references.Row) bool {
		return slices.ContainsFunc(in, func(x references.Row) bool { return x.ID == r.ID }) == add
	})
	if len(rows) == 0 {
		if add {
			return place{}, g, nil, tool.Refuse("they are all in " + p.Path() + " already")
		}
		return place{}, g, nil, tool.Refuse("none of them is in " + p.Path())
	}
	return p, g, rows, nil
}

// createCollection makes a collection, at the top of a library or
// inside a parent collection.
func (m module) createCollection() *tool.Tool {
	return &tool.Tool{
		Name:        "create_collection",
		Areas:       tool.Areas{tool.AreaFiles: tool.Never},
		Title:       "Make a collection",
		Kind:        tool.Action,
		Description: "Make a References collection, only when the person asks for a new one. parent: a collection to put it in (name or path); library: their own when left out.",
		Params:      `{"type":"object","properties":{"name":{"type":"string"},"parent":{"type":"string"},"library":{"type":"string"}},"required":["name"]}`,
		Access:      refsAccess("edit right in the library chosen"),
		Needs:       func() bool { return m.References != nil },
		Timeout:     15 * time.Second, MaxResult: 1000,
		Label: func(a tool.Args) string { return "Making the collection " + a.Str("name") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			where, _, _, name, err := m.making(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			return tool.Proposal{Summary: "Make the collection " + name, Fields: []tool.ActionField{{Label: "Name", Value: name}, {Label: "In", Value: where}}}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			where, g, parent, name, err := m.making(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			made, err := m.References.CreateCollection(ctx, g, references.CollectionEdit{Name: name, Parent: parent})
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: %s/%s made (id %d).", where, name, made.ID), Note: "made",
				Link: "/references/" + strconv.FormatInt(g.Library, 10) + "/c/" + strconv.FormatInt(made.ID, 10)}, nil
		},
	}
}

// making checks a new collection as the person: where it goes (the
// parent's path, or the library's name), the grant there (edit right),
// the parent's id (0: the top) and the name, which no collection beside
// it may already have.
func (m module) making(ctx context.Context, c *tool.Call) (string, references.Grant, int64, string, error) {
	name := strings.Join(strings.Fields(c.Args.Str("name")), " ")
	if name == "" || len([]rune(name)) > 200 || strings.Contains(name, "/") {
		return "", references.Grant{}, 0, "", tool.Refuse("name: 1 to 200 characters, no /")
	}
	var where string
	var g references.Grant
	var parent int64
	var siblings []references.Collection
	if c.Args.Str("parent") != "" {
		pc := *c
		pc.Args = tool.Args{"collection": c.Args["parent"], "library": c.Args["library"]}
		p, pg, err := m.collection(ctx, &pc, references.NeedEdit)
		if err != nil {
			return "", g, 0, "", err
		}
		where, g, parent, siblings = p.Path(), pg, p.coll.ID, p.shelf.colls
	} else {
		a := actor(c.Person)
		shelves, err := m.shelves(ctx, a, c.Args.Str("library"))
		if err != nil {
			return "", g, 0, "", err
		}
		sh := shelves[0] // the person's own library comes first
		if g, err = m.References.Authorize(ctx, a, references.Target{Kind: references.OnLibrary, ID: sh.lib.ID}, references.NeedEdit); errors.Is(err, references.ErrForbidden) {
			return "", g, 0, "", tool.Refuse("you may only read " + sh.lib.Name + ", not change it")
		} else if err != nil {
			return "", g, 0, "", err
		}
		where, siblings = sh.lib.Name, sh.colls
	}
	if slices.ContainsFunc(siblings, func(s references.Collection) bool { return s.Parent == parent && strings.EqualFold(s.Name, name) }) {
		return "", g, 0, "", tool.Refuse(where + "/" + name + " is there already")
	}
	return where, g, parent, name, nil
}

// yearOf is a year as text ("" for none).
func yearOf(y int) string {
	if y <= 0 {
		return ""
	}
	return strconv.Itoa(y)
}

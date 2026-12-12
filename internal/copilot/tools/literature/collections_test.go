package literature

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/copilot/tool"
	"hearth/internal/references"
)

// shelfWorld is the literature world with collections: dan's own library
// holds Heart, Heart/Echo and Valves; the Cardiology team's library (dan
// its owner, gus a guest who may only read) holds Echo. "Echo" alone so
// fits two collections.
type shelfWorld struct {
	*world
	own, team                     references.Grant
	heart, echo, valves, teamEcho int64
}

func newShelfWorld(t *testing.T) *shelfWorld {
	t.Helper()
	w := &shelfWorld{world: newWorld(t)}
	ctx := context.Background()
	a := actor(w.dan)
	libs, err := w.refs.Libraries(ctx, a)
	if err != nil || len(libs) != 2 || libs[1].Name != "Cardiology" {
		t.Fatalf("libraries %+v %v", libs, err)
	}
	grant := func(id int64) references.Grant {
		g, err := w.refs.Authorize(ctx, a, references.Target{Kind: references.OnLibrary, ID: id}, references.NeedEdit)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	w.own, w.team = grant(libs[0].ID), grant(libs[1].ID)
	mk := func(g references.Grant, name string, parent int64) int64 {
		c, err := w.refs.CreateCollection(ctx, g, references.CollectionEdit{Name: name, Parent: parent})
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	w.heart = mk(w.own, "Heart", 0)
	w.echo = mk(w.own, "Echo", w.heart)
	w.valves = mk(w.own, "Valves", 0)
	w.teamEcho = mk(w.team, "Echo", 0)
	return w
}

// in are the record ids directly in a collection.
func (w *shelfWorld) in(t *testing.T, g references.Grant, coll int64) []int64 {
	t.Helper()
	rows, err := w.refs.List(context.Background(), g, references.ListQuery{Collections: []int64{coll}})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return ids
}

// refused says err is a refusal the model reads, containing want.
func refused(t *testing.T, what string, err error, want string) {
	t.Helper()
	if msg, ok := tool.Refusal(err); !ok || !strings.Contains(msg, want) {
		t.Fatalf("%s: want a refusal with %q, got %v", what, want, err)
	}
}

// TestListReferenceCollections: each library the person reads, with its
// right, and its collections as a tree with ids and counts; a guest sees
// the team's library as read only and not dan's own.
func TestListReferenceCollections(t *testing.T) {
	w := newShelfWorld(t)
	res, err := w.run(t, w.dan, "list_reference_collections", tool.Args{}, &sources{})
	want := "My library (may edit; 0 records):\n  Heart (id " + strconv.FormatInt(w.heart, 10) + ", 0)\n    Echo (id " + strconv.FormatInt(w.echo, 10) + ", 0)\n" +
		"  Valves (id " + strconv.FormatInt(w.valves, 10) + ", 0)\nCardiology (may edit; 0 records):\n  Echo (id " + strconv.FormatInt(w.teamEcho, 10) + ", 0)\n"
	if err != nil || !strings.HasPrefix(res.Text, want) || res.Note != "4 collections" {
		t.Fatalf("dan's list: %v\n%s", err, res.Text)
	}
	res, err = w.run(t, w.gus, "list_reference_collections", tool.Args{"library": "cardiology"}, &sources{})
	if err != nil || !strings.HasPrefix(res.Text, "Cardiology (read only; 0 records):\n  Echo (id ") || strings.Contains(res.Text, "Heart") {
		t.Fatalf("the guest's list: %v\n%s", err, res.Text)
	}
	_, err = w.run(t, w.dan, "list_reference_collections", tool.Args{"library": "Nope"}, &sources{})
	refused(t, "an unknown library", err, `no library called "Nope"`)
}

// TestSaveReferencesToCollection: "Echo" fits two collections, so the
// model is told both paths and nothing is saved; a path (any case)
// names one, the proposal shows it and changes nothing, and the run
// puts the paper in it; a paper already in the library joins the
// collection; an unknown name lists the collections; the guest is
// refused in the read-only team library.
func TestSaveReferencesToCollection(t *testing.T) {
	w := newShelfWorld(t)
	ctx := context.Background()
	save := w.tool("save_references")
	call := func(p tool.Person, args tool.Args) *tool.Call {
		return &tool.Call{Person: p, Args: args, Sources: &sources{}}
	}
	_, err := save.Propose(ctx, call(w.dan, tool.Args{"ids": []any{"31194879"}, "collection": "Echo"}))
	refused(t, "the ambiguous name", err, `"Echo" fits 2 collections: My library/Heart/Echo; Cardiology/Echo. Ask the person which one`)
	c := call(w.dan, tool.Args{"ids": []any{"31194879"}, "collection": "heart/ECHO"})
	prop, err := save.Propose(ctx, c)
	if err != nil || prop.Summary != "Save 1 paper to My library/Heart/Echo" || prop.Fields[1] != (tool.ActionField{Label: "Collection", Value: "My library/Heart/Echo"}) {
		t.Fatalf("proposal %+v %v", prop, err)
	}
	if n := len(w.in(t, w.own, w.echo)); n != 0 {
		t.Fatalf("%d in Echo before the yes", n)
	}
	res, err := save.Run(ctx, c)
	if err != nil || res.Text != "Done: 1 added to My library/Heart/Echo, 0 already there." || !strings.HasSuffix(res.Link, "/c/"+strconv.FormatInt(w.echo, 10)) {
		t.Fatalf("save: %+v %v", res, err)
	}
	if got := w.in(t, w.own, w.echo); len(got) != 1 {
		t.Fatalf("Echo holds %v", got)
	}
	res, err = save.Run(ctx, call(w.dan, tool.Args{"ids": []any{"31194879"}, "collection": "valves", "library": "my library"}))
	if err != nil || !strings.Contains(res.Text, "0 added to My library/Valves, 1 already in the library (now in Valves too)") || len(w.in(t, w.own, w.valves)) != 1 {
		t.Fatalf("a paper already there: %+v %v", res, err)
	}
	_, err = save.Propose(ctx, call(w.dan, tool.Args{"ids": []any{"31194879"}, "collection": "Mitral"}))
	refused(t, "an unknown collection", err, `no collection called "Mitral". The collections: My library/Heart/Echo; My library/Heart; My library/Valves; Cardiology/Echo. Ask the person`)
	_, err = save.Propose(ctx, call(w.gus, tool.Args{"ids": []any{"31194879"}, "collection": "Echo"}))
	refused(t, "the guest", err, "you may only read Cardiology")
	if got := w.in(t, w.team, w.teamEcho); len(got) != 0 {
		t.Fatalf("the team's Echo holds %v", got)
	}
}

// TestCollectionMembership: add_to_collection proposes without changing
// anything and then puts the records in; adding again or removing what
// is not there is refused; a record of another library is refused; the
// guest may not take a record out of the read-only team library;
// remove_from_collection takes the record out and it stays in the
// library.
func TestCollectionMembership(t *testing.T) {
	w := newShelfWorld(t)
	ctx := context.Background()
	call := func(p tool.Person, args tool.Args) *tool.Call {
		return &tool.Call{Person: p, Args: args, Sources: &sources{}}
	}
	if _, err := w.tool("save_references").Run(ctx, call(w.dan, tool.Args{"ids": []any{"31194879"}})); err != nil {
		t.Fatal(err)
	}
	if _, err := w.tool("save_references").Run(ctx, call(w.dan, tool.Args{"ids": []any{"31194879"}, "collection": "Cardiology/Echo"})); err != nil {
		t.Fatal(err)
	}
	mine, theirs := w.allIn(t, w.own), w.allIn(t, w.team)
	add, remove := w.tool("add_to_collection"), w.tool("remove_from_collection")
	c := call(w.dan, tool.Args{"records": []any{float64(mine)}, "collection": "Valves"})
	prop, err := add.Propose(ctx, c)
	if err != nil || prop.Summary != "Add 1 record to Valves" || prop.Fields[0].Value != "My library/Valves" || !strings.HasPrefix(prop.Fields[1].Value, "Inhaled corticosteroids") {
		t.Fatalf("proposal %+v %v", prop, err)
	}
	if n := len(w.in(t, w.own, w.valves)); n != 0 {
		t.Fatalf("%d in Valves before the yes", n)
	}
	res, err := add.Run(ctx, c)
	if err != nil || res.Text != "Done: 1 record put in My library/Valves." || len(w.in(t, w.own, w.valves)) != 1 {
		t.Fatalf("add: %+v %v", res, err)
	}
	_, err = add.Propose(ctx, c)
	refused(t, "adding again", err, "all in My library/Valves already")
	_, err = add.Propose(ctx, call(w.dan, tool.Args{"records": []any{strconv.FormatInt(theirs, 10)}, "collection": "Valves"}))
	refused(t, "a record of the team's library", err, "not in My library: record "+strconv.FormatInt(theirs, 10))
	_, err = remove.Propose(ctx, call(w.dan, tool.Args{"records": []any{float64(mine)}, "collection": "Heart"}))
	refused(t, "removing what is not there", err, "none of them is in My library/Heart")
	_, err = remove.Propose(ctx, call(w.gus, tool.Args{"records": []any{float64(theirs)}, "collection": "Echo"}))
	refused(t, "the guest", err, "you may only read Cardiology")
	if n := len(w.in(t, w.team, w.teamEcho)); n != 1 {
		t.Fatalf("the team's Echo holds %d", n)
	}
	res, err = remove.Run(ctx, call(w.dan, tool.Args{"records": []any{float64(mine)}, "collection": "valves"}))
	if err != nil || res.Text != "Done: 1 record taken out of My library/Valves." || len(w.in(t, w.own, w.valves)) != 0 || w.allIn(t, w.own) != mine {
		t.Fatalf("remove: %+v %v", res, err)
	}
}

// allIn is the one record of a library.
func (w *shelfWorld) allIn(t *testing.T, g references.Grant) int64 {
	t.Helper()
	rows, err := w.refs.List(context.Background(), g, references.ListQuery{})
	if err != nil || len(rows) != 1 {
		t.Fatalf("library %d: %d rows, %v", g.Library, len(rows), err)
	}
	return rows[0].ID
}

// TestCreateCollection: a collection is made at the top of the person's
// own library or inside a parent named by path, only after the yes; a
// name already there beside it is refused, and so is the guest in the
// read-only team library.
func TestCreateCollection(t *testing.T) {
	w := newShelfWorld(t)
	ctx := context.Background()
	mk := w.tool("create_collection")
	call := func(p tool.Person, args tool.Args) *tool.Call {
		return &tool.Call{Person: p, Args: args, Sources: &sources{}}
	}
	count := func() int {
		cs, err := w.refs.Collections(ctx, w.own)
		if err != nil {
			t.Fatal(err)
		}
		return len(cs)
	}
	c := call(w.dan, tool.Args{"name": "Doppler", "parent": "Heart/Echo"})
	prop, err := mk.Propose(ctx, c)
	if err != nil || prop.Summary != "Make the collection Doppler" || prop.Fields[1].Value != "My library/Heart/Echo" || count() != 3 {
		t.Fatalf("proposal %+v %v", prop, err)
	}
	res, err := mk.Run(ctx, c)
	if err != nil || !strings.HasPrefix(res.Text, "Done: My library/Heart/Echo/Doppler made") {
		t.Fatalf("make: %+v %v", res, err)
	}
	cs, _ := w.refs.Collections(ctx, w.own)
	if len(cs) != 4 || cs[0].Name != "Doppler" || cs[0].Parent != w.echo {
		t.Fatalf("collections %+v", cs)
	}
	if res, err := mk.Run(ctx, call(w.dan, tool.Args{"name": "Reading list"})); err != nil || !strings.HasPrefix(res.Text, "Done: My library/Reading list made") {
		t.Fatalf("at the top: %+v %v", res, err)
	}
	_, err = mk.Propose(ctx, call(w.dan, tool.Args{"name": "echo", "parent": "Heart"}))
	refused(t, "a name already there", err, "My library/Heart/echo is there already")
	_, err = mk.Propose(ctx, call(w.gus, tool.Args{"name": "Mitral", "library": "Cardiology"}))
	refused(t, "the guest", err, "you may only read Cardiology")
}

// TestSearchReferencesInCollection: a search kept to one collection
// finds what is in it, not what is only under it unless subcollections
// are asked for; with no words it lists the collection; the ambiguous
// name is refused; the guest may search the read-only team library.
func TestSearchReferencesInCollection(t *testing.T) {
	w := newShelfWorld(t)
	ctx := context.Background()
	call := func(p tool.Person, args tool.Args) *tool.Call {
		return &tool.Call{Person: p, Args: args, Sources: &sources{}}
	}
	for _, coll := range []string{"Heart/Echo", "Cardiology/Echo"} {
		if _, err := w.tool("save_references").Run(ctx, call(w.dan, tool.Args{"ids": []any{"31194879"}, "collection": coll})); err != nil {
			t.Fatal(err)
		}
	}
	src := &sources{}
	res, err := w.run(t, w.dan, "search_references", tool.Args{"query": "corticosteroids", "collection": "heart/echo"}, src)
	if err != nil || !strings.HasPrefix(res.Text, "1 record in My library/Heart/Echo:\n[1] Inhaled corticosteroids") ||
		!strings.Contains(res.Text, "(record ") || !strings.Contains(src.links[0], "/r/") {
		t.Fatalf("in Echo: %v\n%s", err, res.Text)
	}
	res, err = w.run(t, w.dan, "search_references", tool.Args{"query": "corticosteroids", "collection": "Heart"}, &sources{})
	if err != nil || res.Note != "nothing found" || !strings.Contains(res.Text, "Nothing in My library/Heart matches") {
		t.Fatalf("Heart alone: %v\n%s", err, res.Text)
	}
	res, err = w.run(t, w.dan, "search_references", tool.Args{"query": "corticosteroids", "collection": "Heart", "subcollections": true}, &sources{})
	if err != nil || !strings.HasPrefix(res.Text, "1 record in My library/Heart and its subcollections:") {
		t.Fatalf("Heart and under it: %v\n%s", err, res.Text)
	}
	if res, err = w.run(t, w.dan, "search_references", tool.Args{"query": "valve", "collection": "Heart/Echo"}, &sources{}); err != nil || res.Note != "nothing found" {
		t.Fatalf("other words: %v\n%s", err, res.Text)
	}
	if res, err = w.run(t, w.dan, "search_references", tool.Args{"collection": "Valves"}, &sources{}); err != nil || res.Text != "Nothing in My library/Valves." {
		t.Fatalf("an empty collection listed: %v\n%s", err, res.Text)
	}
	_, err = w.run(t, w.dan, "search_references", tool.Args{"query": "corticosteroids", "collection": "Echo"}, &sources{})
	refused(t, "the ambiguous name", err, "fits 2 collections")
	res, err = w.run(t, w.gus, "search_references", tool.Args{"query": "corticosteroids", "collection": "Echo"}, &sources{})
	if err != nil || !strings.HasPrefix(res.Text, "1 record in Cardiology/Echo:") {
		t.Fatalf("the guest reads the team's Echo: %v\n%s", err, res.Text)
	}
}

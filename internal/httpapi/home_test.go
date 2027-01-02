package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/db"
)

// Which Home a person gets: the admins' default (files until they
// change it), a person's own choice over it, and the page itself
// carrying that layout's first screen.
func TestHomeLayoutChoice(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("ada", false, "user")
	admin, ada := e.client(), e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, ada.signin("ada", pw), 200)
	layout := func(c *client) any {
		return must(t, c.do("GET", "/api/v1/auth/me", nil), 200).body["theming"].(map[string]any)["homeLayout"]
	}
	if got := layout(ada); got != "files" {
		t.Fatalf("default layout: %v", got)
	}
	in := must(t, admin.do("GET", "/api/v1/theming", nil), 200).body
	in["homeLayout"] = "cards"
	must(t, admin.do("PUT", "/api/v1/theming", in), 422)
	in["homeLayout"] = "overview"
	must(t, admin.do("PUT", "/api/v1/theming", in), 200)
	// An admin page loaded before these settings existed saves without
	// them: both stay as they were.
	older := map[string]any{}
	for k, v := range in {
		if k != "homeLayout" && k != "signinDesign" {
			older[k] = v
		}
	}
	if got := must(t, admin.do("PUT", "/api/v1/theming", older), 200).body; got["homeLayout"] != "overview" || got["signinDesign"] != "split" {
		t.Fatalf("a save without the fields changed them: %v %v", got["homeLayout"], got["signinDesign"])
	}
	if got := layout(ada); got != "overview" {
		t.Fatalf("the admins' default did not reach a person: %v", got)
	}
	mine := must(t, ada.do("GET", "/api/v1/me/theming", nil), 200).body
	if mine["homeLayout"] != "instance" {
		t.Fatalf("personal default: %v", mine["homeLayout"])
	}
	mine["homeLayout"] = "everything"
	must(t, ada.do("PUT", "/api/v1/me/theming", mine), 422)
	mine["homeLayout"] = "today"
	must(t, ada.do("PUT", "/api/v1/me/theming", mine), 200)
	if layout(ada) != "today" || layout(admin) != "overview" {
		t.Fatalf("a person's choice: ada %v, root %v", layout(ada), layout(admin))
	}
	// A page loaded before the setting existed saves without it: the
	// choice stays.
	old := map[string]any{}
	for k, v := range mine {
		if k != "homeLayout" {
			old[k] = v
		}
	}
	must(t, ada.do("PUT", "/api/v1/me/theming", old), 200)
	if layout(ada) != "today" {
		t.Fatalf("a save without the field changed the layout: %v", layout(ada))
	}
	// The page at / carries the chosen layout's data; other pages do not.
	if _, page := ada.get("/"); !strings.Contains(page, `<script id="boot-late"`) || !strings.Contains(page, `"layout":"today"`) {
		t.Fatal("Home's first screen is not in its page")
	}
	if _, page := ada.get("/files"); strings.Contains(page, "boot-late") {
		t.Fatal("Home's data on another page")
	}
	// Back to the admins' default.
	mine["homeLayout"] = "instance"
	must(t, ada.do("PUT", "/api/v1/me/theming", mine), 200)
	if got := layout(ada); got != "overview" {
		t.Fatalf("following the instance again: %v", got)
	}
}

// What others share is no upload of one's own: the first step stays open.
// A guest may share nothing, whatever the share they have allows, so no
// screen offers it them.
func TestHomeStartedShares(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	cleo, greta := e.user("cleo", false, "user"), e.user("greta", false, "guest")
	ada, c, g := e.client(), e.client(), e.client()
	must(t, ada.signin("ada", pw), 200)
	must(t, c.signin("cleo", pw), 200)
	must(t, g.signin("greta", pw), 200)
	must(t, ada.do("PUT", "/api/v1/files/content?path=/Plan.txt", []byte("the plan")), 200)
	for _, id := range []int64{cleo.ID, greta.ID} {
		must(t, ada.do("POST", "/api/v1/shares", map[string]any{"path": "/Plan.txt", "type": "user", "withId": id, "permissions": 19}), 201)
	}
	got := must(t, c.do("GET", "/api/v1/home?layout=files", nil), 200).body
	if s := got["started"].(map[string]any); got["recentFiles"] == nil || s["files"] != false {
		t.Fatalf("a file shared with cleo: %v, started %v", got["recentFiles"], s)
	}
	for who, want := range map[*client]float64{c: 19, g: 3} {
		if it := must(t, who.do("GET", "/api/v1/files/stat?path=/Plan.txt", nil), 200).body; it["permissions"] != want {
			t.Fatalf("permissions %v, want %v", it["permissions"], want)
		}
	}
}

// What each layout's one answer holds, whose it is, and Customize: a
// hidden section is neither sent nor read.
func TestHomeData(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	e.user("ben", false, "user")
	ada, ben := e.client(), e.client()
	must(t, ada.signin("ada", pw), 200)
	must(t, ben.signin("ben", pw), 200)
	fresh := must(t, ada.do("GET", "/api/v1/home?layout=files", nil), 200).body
	if s := fresh["started"].(map[string]any); s["files"] != false || s["shares"] != false || s["mail"] != false || s["events"] != false {
		t.Fatalf("a new account has started nothing: %v", s)
	}
	must(t, ada.do("PUT", "/api/v1/files/content?path=/Plan.txt", []byte("the plan")), 200)
	must(t, ada.do("PUT", "/api/v1/files/favourite", map[string]any{"path": "/Plan.txt", "on": true}), 204)

	files := must(t, ada.do("GET", "/api/v1/home?layout=files", nil), 200).body
	recent := files["recentFiles"].([]any)
	if len(recent) != 1 {
		t.Fatalf("recent: %v", recent)
	}
	first := recent[0].(map[string]any)
	if touch, _ := first["touch"].(map[string]any); first["name"] != "Plan.txt" || touch["actor"] != "ada" || touch["action"] == "" {
		t.Fatalf("recent file and who touched it: %v", first)
	}
	if fav := files["favourites"].([]any); len(fav) != 1 {
		t.Fatalf("favourites: %v", fav)
	}
	st := files["storage"].(map[string]any)
	if st["used"].(float64) != 8 {
		t.Fatalf("storage: %v", st)
	}
	for _, k := range st["kinds"].([]any) {
		k := k.(map[string]any)
		if want := map[string]float64{"documents": 1}[k["kind"].(string)]; k["files"].(float64) != want {
			t.Fatalf("storage by kind: %v", st["kinds"])
		}
	}
	if s := files["started"].(map[string]any); s["files"] != true || s["shares"] != false {
		t.Fatalf("started: %v", s)
	}
	// Nothing of ada's reaches ben.
	if r := must(t, ben.do("GET", "/api/v1/home?layout=files", nil), 200); strings.Contains(string(r.raw), "Plan.txt") {
		t.Fatalf("another person's files: %s", r.raw)
	}

	// Each layout answers its own sections and nothing else.
	over := must(t, ada.do("GET", "/api/v1/home?layout=overview", nil), 200).body
	if _, has := over["recentFiles"]; has || over["storage"] == nil || over["sharing"] == nil || len(over["activity"].([]any)) == 0 {
		t.Fatalf("overview: %v", over)
	}
	devices := over["devices"].([]any)
	if _, ip := devices[0].(map[string]any)["ip"]; len(devices) != 1 || ip || devices[0].(map[string]any)["current"] != true {
		t.Fatalf("devices, without addresses: %v", devices)
	}
	today := must(t, ada.do("GET", "/api/v1/home?layout=today", nil), 200).body
	if _, has := today["storage"]; has || len(today["recentFiles"].([]any)) != 1 {
		t.Fatalf("today: %v", today)
	}
	must(t, ada.do("GET", "/api/v1/home?layout=cards", nil), 422)

	// Customize: the order and the hidden ones, kept; a hidden section's
	// data is not read at all.
	if c := must(t, ada.do("GET", "/api/v1/me/home", nil), 200).body; c["custom"] != false {
		t.Fatalf("before any choice: %v", c)
	}
	must(t, ada.do("PUT", "/api/v1/me/home", map[string]any{"order": []string{"tasks", "recent-files", "tasks"}, "hidden": []string{"storage", "favourites"}}), 200)
	c := must(t, ada.do("GET", "/api/v1/me/home", nil), 200).body
	if c["custom"] != true || fmt.Sprint(c["order"]) != "[tasks recent-files]" || fmt.Sprint(c["hidden"]) != "[storage favourites]" {
		t.Fatalf("customize: %v", c)
	}
	files = must(t, ada.do("GET", "/api/v1/home?layout=files", nil), 200).body
	if files["storage"] != nil || files["favourites"] != nil || len(files["recentFiles"].([]any)) != 1 {
		t.Fatalf("hidden sections still answered: %v", files)
	}
	if _, page := ada.get("/"); !strings.Contains(page, `"hidden":["storage","favourites"]`) {
		t.Fatal("the Customize choice is not in Home's page")
	}
}

// An all-day event is on Home while its day lasts where the person is,
// not until UTC's midnight.
func TestHomeAllDayInTheirZone(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	ada := e.client()
	must(t, ada.signin("ada", pw), 200)
	now := time.Now()
	// Where the date is another than UTC's now: behind it in UTC's
	// morning, ahead of it in its afternoon.
	name := "Etc/GMT+12"
	if now.UTC().Hour() >= 12 {
		name = "Pacific/Kiritimati"
	}
	zone, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	must(t, ada.do("PUT", "/api/v1/me/timezone", map[string]string{"timeZone": name}), 200)
	cals := must(t, ada.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	path := fmt.Sprintf("/api/v1/pim/calendars/%d/events", int(cals[0].(map[string]any)["id"].(float64)))
	for title, off := range map[string]int{"Over": -1, "Today": 0, "Tomorrow": 1} {
		day := now.In(zone).AddDate(0, 0, off)
		must(t, ada.do("POST", path, map[string]any{"title": title, "allDay": true,
			"start": day.Format(time.DateOnly), "end": day.AddDate(0, 0, 1).Format(time.DateOnly)}), 201)
	}
	var got []string
	for _, ev := range must(t, ada.do("GET", "/api/v1/home?layout=today", nil), 200).body["events"].([]any) {
		got = append(got, ev.(map[string]any)["title"].(string))
	}
	if fmt.Sprint(got) != "[Today Tomorrow]" {
		t.Fatalf("all-day events in %s: %v", name, got)
	}
}

// Home's answer costs the same number of statements whether a person has
// a handful of files or hundreds: nothing in it asks once per file.
// Measured as the fewest over a few tries, so a stray background
// statement cannot pass for a cost.
func TestHomeCost(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	ada := e.client()
	must(t, ada.signin("ada", pw), 200)
	put := func(from, to int) {
		for i := from; i < to; i++ {
			must(t, ada.do("PUT", fmt.Sprintf("/api/v1/files/content?path=/f%03d.txt", i), []byte("x")), 200)
		}
	}
	cost := func(layout string) int64 {
		best := int64(1 << 62)
		for range 5 {
			before := db.QueryCount()
			must(t, ada.do("GET", "/api/v1/home?layout="+layout, nil), 200)
			best = min(best, db.QueryCount()-before)
		}
		return best
	}
	put(0, 5)
	few := map[string]int64{}
	for _, l := range []string{"files", "overview", "today"} {
		few[l] = cost(l)
	}
	put(5, 150)
	for _, l := range []string{"files", "overview", "today"} {
		many := cost(l)
		t.Logf("%s: %d statements with 5 files, %d with 150", l, few[l], many)
		if many != few[l] {
			t.Errorf("%s: %d statements with 150 files, %d with 5: something asks once per file", l, many, few[l])
		}
		// The ceiling: what the layouts cost when this was written (files
		// 32, overview 21, today 24) and a little room. More means a
		// section started asking in several steps for what one would do.
		if many > homeStatements[l] {
			t.Errorf("%s: %d statements, over its budget of %d", l, many, homeStatements[l])
		}
	}
}

// homeStatements is the most statements one answer of each layout may
// cost (TestHomeCost).
var homeStatements = map[string]int64{"files": 36, "overview": 25, "today": 28}

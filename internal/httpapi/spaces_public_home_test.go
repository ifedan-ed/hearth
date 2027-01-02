package httpapi_test

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

// A whole space published to the web shows its home as the space does
// (internal/spaces include.go, publichome.go, site/home.go): news as
// cards with their pictures, and only what the link's manager included:
// news (on unless turned off), one folder of a library, the home's
// tables one by one. Every address on the page is the link's own; what is
// not included answers 404 on the public routes, and nothing beyond what
// the space's own permissions let a reader see leaks (no row or library
// with permissions of its own, nothing outside the shared folder).
func TestSpacePublicHome(t *testing.T) {
	w := newSpaceWorld(t)
	r := must(t, w.owner.do("POST", "/api/v1/spaces", map[string]any{"title": "Garden club", "template": "club"}), 201)
	space := num(t, r.body, "id")
	slug := r.body["slug"].(string)
	b := fmt.Sprintf("/api/v1/spaces/%d", space)
	c := must(t, w.owner.do("GET", b+"/contents", nil), 200)
	lists := map[string]int64{}
	for _, l := range list(c, "lists") {
		lists[obj(l)["title"].(string)] = int64(obj(l)["id"].(float64))
	}
	libs := list(c, "libraries")
	if len(libs) == 0 || lists["Events"] == 0 || lists["To do"] == 0 || lists["Members"] == 0 {
		t.Fatalf("club contents: %s", c.raw)
	}
	lib := int64(obj(libs[0])["id"].(float64))

	// The shared folder with a file; a file beside it, outside; a
	// picture for the news; a library with permissions of its own (the
	// owner alone) with a file in it.
	must(t, w.owner.do("POST", fmt.Sprintf("%s/libraries/%d/folders", b, lib), map[string]any{"path": "/Public"}), 201)
	must(t, w.owner.do("PUT", fmt.Sprintf("%s/libraries/%d/content?path=/Public/minutes-march.txt", b, lib), []byte("minutes body")), 200)
	must(t, w.owner.do("PUT", fmt.Sprintf("%s/libraries/%d/content?path=/Public/book.pdf", b, lib), []byte("%PDF-book")), 200)
	must(t, w.owner.do("PUT", fmt.Sprintf("%s/libraries/%d/content?path=/budget-draft.txt", b, lib), []byte("draft budget")), 200)
	must(t, w.owner.do("PUT", fmt.Sprintf("%s/libraries/%d/content?path=/beds.png", b, lib), tinyPNG()), 200)
	hidden := num(t, must(t, w.owner.do("POST", b+"/libraries", map[string]any{"title": "Board only"}), 201).body, "id")
	must(t, w.owner.do("PUT", b+"/permissions", map[string]any{"object": map[string]any{"kind": "library", "id": hidden},
		"grants": []any{map[string]any{"kind": "user", "id": w.ownerID, "level": "full"}}}), 200)
	must(t, w.owner.do("PUT", fmt.Sprintf("%s/libraries/%d/content?path=/salaries.txt", b, hidden), []byte("secret pay")), 200)

	// Rows: an event, two tasks, one of them with permissions of its own.
	item := func(list int64, data map[string]any) int64 {
		return num(t, must(t, w.owner.do("POST", fmt.Sprintf("%s/lists/%d/items", b, list), map[string]any{"data": data}), 201).body, "id")
	}
	item(lists["Events"], map[string]any{"title": "Pruning morning", "start": "2030-03-12T09:00:00Z"})
	item(lists["To do"], map[string]any{"title": "Buy compost", "due_date": "2030-03-01"})
	private := item(lists["To do"], map[string]any{"title": "Board pay review"})
	must(t, w.owner.do("PUT", b+"/permissions", map[string]any{"object": map[string]any{"kind": "item", "id": private, "listId": lists["To do"]},
		"grants": []any{map[string]any{"kind": "user", "id": w.ownerID, "level": "full"}}}), 200)

	// A news post with a picture and words, published.
	np := must(t, w.owner.do("POST", b+"/pages", map[string]any{"kind": "news", "title": "Two new raised beds", "content": map[string]any{"blocks": []any{
		map[string]any{"id": "pic", "kind": "image", "span": 3, "libraryId": lib, "path": "/beds.png", "alt": "Beds"},
		map[string]any{"id": "t", "kind": "text", "span": 3, "text": "The beds by the shed are in. teaserword"},
	}}}), 201)
	must(t, w.owner.do("POST", fmt.Sprintf("%s/pages/%d/publish", b, num(t, np.body, "id")), map[string]any{}), 200)
	newsSlug := np.body["slug"].(string)

	// The dialog's default: news, no files, no tables.
	sl := must(t, w.owner.do("POST", b+"/public-links", map[string]any{"kind": "space"}), 201)
	path := sl.body["path"].(string)
	link := int64(sl.body["id"].(float64))
	anon := newVisitor(t, w.e)
	status, body, _ := anon.get(path)
	if status != 200 {
		t.Fatalf("home: %d %s", status, body)
	}
	// Sign in is the one address that leaves the link: the space itself.
	body = signInAt(t, body, "/spaces/"+slug)
	if !strings.Contains(body, "Two new raised beds") || !strings.Contains(body, "teaserword") ||
		!strings.Contains(body, `src="`+path+"/"+newsSlug+`/img/pic"`) {
		t.Errorf("home lacks the news card with its picture: %s", body)
	}
	for _, not := range []string{"Coming up", "To do", "Latest files", "Pruning morning", "Buy compost", "minutes-march", ">Files<", `="/spaces/`} {
		if i := strings.Index(body, not); i >= 0 {
			t.Errorf("a link without files or tables shows %q: %s", not, body[max(0, i-200):min(len(body), i+200)])
		}
	}
	checkAddresses(t, anon, path, body)
	for _, p := range []string{fmt.Sprintf("/-/files/%d/", lib), fmt.Sprintf("/-/files/%d/Public/", lib), fmt.Sprintf("/-/files/%d/Public/minutes-march.txt", lib)} {
		if s, _, _ := anon.get(path + p); s != 404 {
			t.Errorf("%s answers %d without files", p, s)
		}
	}

	// What may be included: the space's own libraries, the home's tables
	// (not Members, which the home does not show).
	parts := must(t, w.owner.do("GET", b+"/public-link-parts", nil), 200)
	if !strings.Contains(string(parts.raw), `"Events"`) || !strings.Contains(string(parts.raw), `"To do"`) ||
		strings.Contains(string(parts.raw), "Members") || strings.Contains(string(parts.raw), "Board only") {
		t.Errorf("parts: %s", parts.raw)
	}
	must(t, w.stranger.do("GET", b+"/public-link-parts", nil), 404)

	if inc, _ := sl.body["include"].(map[string]any); inc == nil || inc["news"] != true || inc["files"] != nil || len(inc["lists"].([]any)) != 0 {
		t.Errorf("default include: %s", sl.raw)
	}

	// Who may choose, and what: the space's managers; the home's tables,
	// the space's own libraries, a folder that is there; only a whole
	// space's link.
	inc := fmt.Sprintf("%s/public-links/%d", b, link)
	set := func(c *client, in map[string]any, status int) resp {
		return must(t, c.do("PUT", inc, map[string]any{"include": in}), status)
	}
	set(w.stranger, map[string]any{"news": true}, 404)
	set(w.owner, map[string]any{"lists": []int64{lists["Members"]}}, 422)
	set(w.owner, map[string]any{"files": map[string]any{"libraryId": hidden, "path": "/"}}, 422)
	set(w.owner, map[string]any{"files": map[string]any{"libraryId": lib, "path": "/Nowhere"}}, 422)
	set(w.owner, map[string]any{"files": map[string]any{"libraryId": lib, "path": "/beds.png"}}, 422)
	wl := must(t, w.owner.do("POST", b+"/public-links", map[string]any{"kind": "wiki"}), 201)
	must(t, w.owner.do("PUT", fmt.Sprintf("%s/public-links/%d", b, int64(wl.body["id"].(float64))), map[string]any{"include": map[string]any{"news": true}}), 422)
	must(t, w.owner.do("POST", b+"/public-links", map[string]any{"kind": "wiki", "include": map[string]any{"lists": []int64{lists["Events"]}}}), 422)

	// News off: no cards, no posts in the navigation, the post's address
	// and its picture gone.
	set(w.owner, map[string]any{"news": false}, 200)
	_, body, _ = anon.get(path)
	if strings.Contains(body, "Two new raised beds") || strings.Contains(body, "What&#39;s new") {
		t.Errorf("news shows though off: %s", body)
	}
	for _, p := range []string{"/" + newsSlug, "/" + newsSlug + "/img/pic"} {
		if s, _, _ := anon.get(path + p); s != 404 {
			t.Errorf("%s answers %d with news off", p, s)
		}
	}

	// One table: its rows, never a row with permissions of its own; the
	// other table left out whole.
	got := set(w.owner, map[string]any{"news": true, "lists": []int64{lists["To do"]}}, 200)
	if l := obj(got.body["include"])["lists"].([]any); len(l) != 1 || int64(l[0].(float64)) != lists["To do"] {
		t.Errorf("include: %s", got.raw)
	}
	_, body, _ = anon.get(path)
	for _, want := range []string{"To do", "Buy compost", "Two new raised beds"} {
		if !strings.Contains(body, want) {
			t.Errorf("a link with To do lacks %q", want)
		}
	}
	for _, not := range []string{"Board pay review", "Coming up", "Pruning morning", "Latest files", "minutes-march"} {
		if strings.Contains(body, not) {
			t.Errorf("a link with To do only shows %q", not)
		}
	}
	checkAddresses(t, anon, path, body)

	// Both tables and the folder /Public: its files at the link's own
	// addresses, downloads; nothing outside it, nothing of the library
	// with its own permissions, no way out of the folder.
	set(w.owner, map[string]any{"news": true, "lists": []int64{lists["Events"], lists["To do"]},
		"files": map[string]any{"libraryId": lib, "path": "/Public/"}}, 200)
	_, body, _ = anon.get(path)
	for _, want := range []string{"Coming up", "Pruning morning", "12 Mar 2030, 09:00 UTC", "Latest files", "minutes-march.txt", fmt.Sprintf(`href="%s/-/files/%d/Public/"`, path, lib)} {
		if !strings.Contains(body, want) {
			t.Errorf("a link with files lacks %q: %s", want, body)
		}
	}
	for _, not := range []string{"budget-draft", "Board only", "salaries"} {
		if strings.Contains(body, not) {
			t.Errorf("a link with /Public shows %q", not)
		}
	}
	checkAddresses(t, anon, path, body)
	s, dl, h := anon.get(fmt.Sprintf("%s/-/files/%d/Public/minutes-march.txt", path, lib))
	book := fmt.Sprintf("%s/-/files/%d/Public/book.pdf", path, lib)
	for query, disposition := range map[string]string{"": "attachment", "?view=1": "inline"} {
		status, data, headers := anon.get(book + query)
		if status != 200 || data != "%PDF-book" || !strings.HasPrefix(headers.Get("Content-Disposition"), disposition) {
			t.Errorf("published PDF %q: %d %q %v", query, status, data, headers)
		}
	}
	if status, _, _ := anon.get(fmt.Sprintf("%s/-/files/%d/budget-draft.txt?view=1", path, lib)); status != 404 {
		t.Errorf("outside published folder: %d", status)
	}
	if s != 200 || dl != "minutes body" || !strings.HasPrefix(h.Get("Content-Disposition"), "attachment") || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("download: %d %q %v", s, dl, h)
	}
	if s, got, _ := anon.get(fmt.Sprintf("%s/-/files/%d/Public/", path, lib)); s != 200 || !strings.Contains(got, "minutes-march.txt") || strings.Contains(got, "budget-draft") ||
		!strings.Contains(got, fmt.Sprintf(`href="/spaces/%s/libraries/%d?path=%%2FPublic"`, slug, lib)) {
		t.Errorf("folder page: %d %s", s, got)
	}
	for _, p := range []string{
		fmt.Sprintf("/-/files/%d/", lib), fmt.Sprintf("/-/files/%d/budget-draft.txt", lib), fmt.Sprintf("/-/files/%d/beds.png", lib),
		fmt.Sprintf("/-/files/%d/Public/..%%2Fbudget-draft.txt", lib), fmt.Sprintf("/-/files/%d/Public/%%2E%%2E/budget-draft.txt", lib),
		fmt.Sprintf("/-/files/%d/", hidden), fmt.Sprintf("/-/files/%d/salaries.txt", hidden),
		fmt.Sprintf("/-/files/%d/Public/nothing.txt", lib), "/-/files/x/",
	} {
		if s, got, _ := anon.get(path + p); s != 404 || strings.Contains(got, "secret pay") || strings.Contains(got, "draft budget") {
			t.Errorf("%s answers %d", p, s)
		}
	}
	// The choice reads back as saved (Settings' switches).
	links := must(t, w.owner.do("GET", b+"/public-links", nil), 200)
	if !strings.Contains(string(links.raw), `"path":"/Public"`) {
		t.Errorf("links: %s", links.raw)
	}

	// The frame is the space's own: its navigation lists Home, the shared
	// folder, Pages, News, Wiki and the included tables, and nothing a
	// visitor cannot use.
	_, body, _ = anon.get(path)
	nav := part(body, `<nav class="app-navigation"`, "</nav>")
	for _, want := range []string{`class="nav-item active" aria-current="page"`, ">Home<", ">Files<", ">Public<", ">Pages<", ">News<", ">Wiki<", ">Tables<", ">Events<", ">To do<",
		path + "/-/pages", path + "/-/news", path + "/-/wiki", fmt.Sprintf("%s/-/tables/%d", path, lists["To do"])} {
		if !strings.Contains(nav, want) {
			t.Errorf("the navigation lacks %q: %s", want, nav)
		}
	}
	for _, not := range []string{"Members", "Forms", "Links", "Contents", "Settings", "All spaces", "New "} {
		if strings.Contains(nav, not) {
			t.Errorf("the navigation shows %q", not)
		}
	}
	if !strings.Contains(body, `class="space-header"`) || !strings.Contains(body, `role="search"`) {
		t.Errorf("no space header with its search: %s", body)
	}
	for _, not := range []string{"Add a comment", ">Edit<", "Version "} {
		if strings.Contains(body, not) {
			t.Errorf("the public home shows %q", not)
		}
	}
	// The stylesheet is the link's own address, kept by the browser, and
	// holds the app's rules for the navigation and the header.
	css := regexp.MustCompile(`href="(` + regexp.QuoteMeta(path) + `/-/site\.[0-9a-f]+\.css)"`).FindStringSubmatch(body)
	if css == nil {
		t.Fatalf("no stylesheet: %s", body)
	}
	s, sheet, h := anon.get(css[1])
	if s != 200 || !strings.HasPrefix(h.Get("Content-Type"), "text/css") || !strings.Contains(h.Get("Cache-Control"), "immutable") ||
		!strings.Contains(sheet, ".nav-item.active") || !strings.Contains(sheet, ".space-head-row") || !strings.Contains(sheet, "prefers-color-scheme: dark") {
		t.Errorf("stylesheet: %d %v", s, h)
	}
	// The lists behind the navigation's rows: the pages (the home marked),
	// the news as cards, the wiki, a table's rows without the row that
	// has permissions of its own and without the columns that name
	// people.
	s, html, _ := anon.get(path + "/-/pages")
	if s != 200 || !strings.Contains(html, `aria-label="Pages"`) || !strings.Contains(html, ">Home</span>") {
		t.Errorf("pages: %d %s", s, html)
	}
	checkAddresses(t, anon, path, html)
	s, html, _ = anon.get(path + "/-/news")
	if s != 200 || !strings.Contains(html, "Two new raised beds") || !strings.Contains(html, "teaserword") || !strings.Contains(html, `class="news-card"`) {
		t.Errorf("news: %d %s", s, html)
	}
	checkAddresses(t, anon, path, html)
	if s, html, _ = anon.get(path + "/-/wiki"); s != 200 || !strings.Contains(html, `class="space-page wide"`) {
		t.Errorf("wiki: %d %s", s, html)
	}
	s, html, _ = anon.get(fmt.Sprintf("%s/-/tables/%d", path, lists["To do"]))
	html = signInAt(t, html, fmt.Sprintf("/spaces/%s/lists/%d", slug, lists["To do"]))
	if s != 200 || !strings.Contains(html, "Buy compost") || !strings.Contains(html, "1 Mar 2030") || strings.Contains(html, "Board pay review") ||
		strings.Contains(html, "Assigned to") || !strings.Contains(html, `class="nav-item active" aria-current="page"`) {
		t.Errorf("table: %d %s", s, html)
	}
	checkAddresses(t, anon, path, html)
	if _, html, _ = anon.get(fmt.Sprintf("%s/-/tables/%d", path, lists["Events"])); !strings.Contains(html, "12 Mar 2030, 09:00 UTC") {
		t.Errorf("an event's time: %s", html)
	}
	// The news post reads as the space's: its date, never who wrote it.
	s, html, _ = anon.get(path + "/" + newsSlug)
	html = signInAt(t, html, fmt.Sprintf("/spaces/%s/pages/%d", slug, num(t, np.body, "id")))
	if s != 200 || !strings.Contains(html, `class="pg-grid"`) || !strings.Contains(html, ">News</span>") || strings.Contains(html, "Olive") {
		t.Errorf("news post: %d %s", s, html)
	}
	// What the link does not include is not there: a table the home
	// does not show, any other address under "-".
	for _, p := range []string{fmt.Sprintf("/-/tables/%d", lists["Members"]), "/-/tables/x", "/-/tables/0", "/-/members", "/-/settings", "/-/site.css"} {
		if s, _, _ := anon.get(path + p); s != 404 {
			t.Errorf("%s answers %d", p, s)
		}
	}
	// News and the tables off: their rows leave the navigation and
	// their lists answer 404.
	set(w.owner, map[string]any{"news": false, "files": map[string]any{"libraryId": lib, "path": "/Public"}}, 200)
	_, body, _ = anon.get(path)
	nav = part(body, `<nav class="app-navigation"`, "</nav>")
	for _, not := range []string{">News<", ">Tables<", ">To do<"} {
		if strings.Contains(nav, not) {
			t.Errorf("the navigation still shows %q", not)
		}
	}
	for _, p := range []string{"/-/news", fmt.Sprintf("/-/tables/%d", lists["To do"])} {
		if s, _, _ := anon.get(path + p); s != 404 {
			t.Errorf("%s answers %d though not included", p, s)
		}
	}
	checkAddresses(t, anon, path, body)

	// A taken-down link takes its files with it.
	must(t, w.owner.do("DELETE", inc, nil), 204)
	if s, _, _ := anon.get(fmt.Sprintf("%s/-/files/%d/Public/minutes-march.txt", path, lib)); s == 200 {
		t.Errorf("a taken-down link still downloads")
	}
}

// part is the part of s from start up to end ("" when not there).
func part(s, start, end string) string {
	i := strings.Index(s, start)
	if i < 0 {
		return ""
	}
	j := strings.Index(s[i:], end)
	if j < 0 {
		return s[i:]
	}
	return s[i : i+j]
}

// signInRE is a public page's Sign in link: beside the search, and at
// the foot of the phone's drawer.
var signInRE = regexp.MustCompile(`<a href="([^"]*)" class="[^"]*" rel="nofollow">(?:<svg.*?</svg>)?(?:<span class="nav-item-name">)?Sign in`)

// signInAt checks that a public page's Sign in links (two: the header's
// and the drawer's) lead to want, and returns the page without them:
// they are the only addresses on it that leave the link.
func signInAt(t *testing.T, body, want string) string {
	t.Helper()
	found := signInRE.FindAllStringSubmatch(body, -1)
	if len(found) != 2 {
		t.Errorf("%d Sign in links, want 2", len(found))
	}
	for _, m := range found {
		if got := strings.ReplaceAll(m[1], "&amp;", "&"); got != want {
			t.Errorf("Sign in leads to %q, want %q", got, want)
		}
	}
	return signInRE.ReplaceAllString(body, "<a>Sign in")
}

var addrRE = regexp.MustCompile(`(?:href|src|action)="([^"]*)"`)

// checkAddresses fails for any address on a public page that is not the
// link's own, the web's or mail's, and for any of the link's own that
// does not open for a visitor.
func checkAddresses(t *testing.T, v *visitor, base, body string) {
	t.Helper()
	body = signInRE.ReplaceAllString(body, "<a>Sign in")
	for _, m := range addrRE.FindAllStringSubmatch(body, -1) {
		a := strings.ReplaceAll(m[1], "&amp;", "&")
		switch {
		case strings.Contains(a, "/img/") && os.Getenv("TEST_IMAGE_ENGINE") == "":
			// Pictures are drawn by the picture engine (not built here).
		case a == base || strings.HasPrefix(a, base+"/") || strings.HasPrefix(a, base+"?"):
			if s, _, _ := v.get(a); s != 200 {
				t.Errorf("%s answers %d", a, s)
			}
		case strings.HasPrefix(a, "https://"), strings.HasPrefix(a, "http://"), strings.HasPrefix(a, "mailto:"), strings.HasPrefix(a, "#"):
		default:
			t.Errorf("an address that is not the link's: %s", a)
		}
	}
}

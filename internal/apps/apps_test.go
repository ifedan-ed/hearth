package apps_test

import (
	"slices"
	"strings"
	"testing"

	"hearth/internal/apps"
)

// TestEveryAppSaysWhatOffMeans: a new entry names its addresses and what
// stops, the apps it needs exist, and no address is two apps' or both an
// app's and Core's.
func TestEveryAppSaysWhatOffMeans(t *testing.T) {
	seen, owner := map[string]bool{}, map[string]string{}
	for _, a := range apps.All {
		if a.ID == "" || a.Name == "" || seen[a.ID] {
			t.Errorf("%q: an app needs an id of its own and a name", a.ID)
		}
		seen[a.ID] = true
		if a.Always != "" {
			if len(a.API) > 0 || len(a.Stops) > 0 {
				t.Errorf("%s is never off, so nothing goes with it", a.ID)
			}
			continue
		}
		if len(a.API) == 0 || len(a.Pages) == 0 {
			t.Errorf("%s names no address: turned off, it would still answer", a.ID)
		}
		if len(a.Stops) == 0 {
			t.Errorf("%s does not say what stops for people", a.ID)
		}
		for _, s := range a.Stops {
			if s == "" || strings.HasSuffix(s, ".") {
				t.Errorf("%s: %q is one line without a full stop", a.ID, s)
			}
		}
		for _, n := range a.Needs {
			if b, ok := apps.ByID(n); !ok || b.Always != "" {
				t.Errorf("%s needs %q, which is no app that can be off", a.ID, n)
			}
		}
		for _, p := range a.API {
			if owner[p] != "" || slices.Contains(apps.Core, p) {
				t.Errorf("%s is %s's and also %s", p, a.ID, owner[p]+" or Core's")
			}
			owner[p] = a.ID
		}
		for _, x := range a.Except {
			if !apps.Under(x, a.API) {
				t.Errorf("%s: %s is no exception, it is not below the app's addresses", a.ID, x)
			}
		}
	}
}

func TestOwners(t *testing.T) {
	for path, want := range map[string]string{
		"/tasks": "tasks", "/tasks/lists/3/sections": "tasks", "/tasksx": "", "/files/list": "", "/pim/collections/4": "",
		"/reader/3": "reader", "/reader/lookup": "", "/reader/lookup/state": "", "/sign/abc/sign": "pdf", "/signing/ca.crl": "pdf",
		"/talk/calls/hook": "", "/talk/meet/tok/call": "", "/meetings/coming": "meetings", "/meetings/plugnmeet/webhook": "", "/interviews/3/send": "meetings", "/interview-seasons/3": "meetings", "/interview-dates/tok": "meetings", "/interview/tok/items/r1-0/call": "meetings", "/me/reader": "", "/talk/rooms": "talk", "/wopi/files/1": "", "/admin/talk/stickers": "",
	} {
		if got := apps.OfAPI(path); got != want {
			t.Errorf("OfAPI(%s) = %q, want %q", path, got, want)
		}
	}
	for link, want := range map[string]string{
		"/mail?open=1:x": "mail", "/talk/r/4?thread=2": "talk", "/spaces/approvals": "spaces", "/sign/tok": "pdf", "/files": "", "/files/library": "reader", "": "",
	} {
		if got := apps.OfPage(link); got != want {
			t.Errorf("OfPage(%s) = %q, want %q", link, got, want)
		}
	}
	if apps.OfDAV("/remote.php/dav/files/dan/x") != "" || apps.OfDAV("/remote.php/dav/calendars/dan/personal/") != "calendar" {
		t.Error("the DAV addresses")
	}
}

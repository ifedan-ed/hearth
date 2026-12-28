// Package apps is the one list of Hearth's apps a server may offer or
// leave out (Administration, Apps; APPS_OFF): for each, what goes with it
// when it is off. Everything that has to know, the address gate, the
// notifications, the search, Home and the Copilot's tools, reads it from
// here (internal/appswitch), so an app is switched in one place and no
// module asks about another.
//
// It is data only and imports nothing of Hearth's, so the configuration's
// reader can check APPS_OFF against it.
//
// Adding an app is adding its entry. The tests fail until every address
// of the API, every tool of the Copilot and every web module either
// belongs to an entry or is named in Core as always there
// (internal/httpapi, TestEveryAddressHasItsApp).
package apps

import (
	"slices"
	"strings"
)

// App is one app and what "off" takes with it.
type App struct {
	// ID is its web module's id (web/src/modules) and its id in Boot.apps.
	ID   string
	Name string
	// Always, when set, is why it cannot be switched off.
	Always string
	// Needs are the apps it cannot run without: while one of them is off
	// it is off too, whatever its own switch says.
	Needs []string
	// Parts are the web modules that go with it besides its own: what
	// lives inside it (Signing in PDF).
	Parts []string
	// API are its addresses under /api/v1: each one and everything under
	// it is refused while it is off. Except are addresses below them that
	// stay, each used by something else that is still on.
	API    []string
	Except []string
	// Pages are its addresses in the web app (which says in a sentence
	// that the app is off). A notification that leads to one is not made.
	Pages []string
	// Public are its pages for people outside, drawn by the server or
	// opened without signing in: answered with a page that says it is not
	// available.
	Public []string
	// DAV are its addresses for phones and calendar programs.
	DAV []string
	// Bell are the kinds of notification that are its own.
	Bell []string
	// Kinds and Scopes are its documents in the content index: by kind,
	// or by the beginning of their scope.
	Kinds, Scopes []string
	// Home are its sections on Home whose data the server reads.
	Home []string
	// Tools are the Copilot's tools that work on it.
	Tools []string
	// Stops are what an admin reads before switching it off, one short
	// line each: what stops for people beyond the app's own screens.
	Stops []string
	// Late: it sends reminders or mail at their time, and what falls due
	// while it is off is not sent later (said before it is switched off).
	Late bool
}

// All are the apps, in the order of the web app's launcher.
var All = []App{
	{
		ID: "mail", Name: "Mail",
		API: []string{"/mail"}, Pages: []string{"/mail"}, Public: []string{"/mail-frame"},
		Bell: []string{"mail"}, Kinds: []string{"mail"},
		Tools: []string{"draft_mail", "forward_mail", "organise_mail", "read_mail", "reply_mail", "search_mail", "send_mail"},
		Stops: []string{"New mail is no longer announced; it still arrives at the mail server", "Mail already scheduled is still sent"},
	},
	{
		ID: "talk", Name: "Talk",
		// Meetings are Calendar's and Appointments': their pages (/meet,
		// /join) ask under /talk/meet and need no chat, so a server can
		// have them without Talk, on LiveKit or another service. LiveKit
		// (its recorder too) and the phone line report to Talk's addresses for
		// them.
		API: []string{"/talk"}, Except: []string{"/talk/meet", "/talk/calls/hook", "/talk/dialin", "/talk/recorder"}, Pages: []string{"/talk"},
		Bell:  []string{"talk"},
		Stops: []string{"Chats and calls stop, and Hearth Talk on phones no longer connects", "Meeting links from Calendar and Appointments go on, whichever service holds them"},
	},
	{
		ID: "calendar", Name: "Calendar", Late: true,
		// The collections' own addresses hold calendars, task lists and
		// address books alike: they are judged by what each one is
		// (OfCollection), not by the address.
		API: []string{"/pim/calendars", "/pim/events", "/pim/free-busy"}, Pages: []string{"/calendar"},
		Public: []string{"/p/answer", "/p/calendar"}, DAV: []string{"/remote.php/dav/calendars"},
		Bell: []string{"calendar"}, Kinds: []string{"event"}, Home: []string{"upcoming-events"},
		Tools: []string{"answer_invitation", "cancel_event", "change_event", "create_event", "invite_people", "list_events"},
		Stops: []string{"Calendars stop syncing with phones and other programs", "No reminders for events and no invitations by mail", "Answer links in invitations and published calendars stop working"},
	},
	{
		// The page that lists meetings only: they are made in Calendar and
		// Appointments, whose links go on (Talk's entry). A meeting server
		// reports below its address.
		ID: "meetings", Name: "Meetings",
		// Interview days are its own, with the pages of the people in them.
		API: []string{"/meetings", "/interviews", "/interview", "/interview-seasons", "/interview-dates"}, Except: []string{"/meetings/plugnmeet"}, Pages: []string{"/meetings"}, Public: []string{"/interview"},
		Stops: []string{"No list of past meetings, and no Meet now", "Links of interview days say they are not available", "Meeting links from Calendar and Appointments go on"},
	},
	{
		ID: "contacts", Name: "Contacts",
		API: []string{"/contacts"}, Pages: []string{"/contacts"}, DAV: []string{"/remote.php/dav/addressbooks"},
		Kinds: []string{"contact"}, Tools: []string{"save_contact", "search_contacts"},
		Stops: []string{"Contacts stop syncing with phones and other programs", "Mail and Calendar still suggest the people in it"},
	},
	{
		ID: "tasks", Name: "Tasks", Late: true, Needs: []string{"calendar"},
		API: []string{"/tasks"}, Pages: []string{"/tasks"},
		Bell: []string{"tasks"}, Kinds: []string{"task"}, Home: []string{"tasks"},
		Tools: []string{"change_task", "complete_task", "create_task", "list_tasks"},
		Stops: []string{"Task lists stop syncing with phones and other programs", "No reminders for tasks"},
	},
	{
		ID: "files", Name: "Files",
		Always: "Every other app keeps its files here",
	},
	{
		ID: "copilot", Name: "Copilot",
		API: []string{"/copilot", "/me/copilot"}, Pages: []string{"/copilot"},
		Stops: []string{"No drafted replies in Mail"},
	},
	{
		ID: "reader", Name: "Library and reader",
		// Look up, translation and reading aloud serve PDFs and the
		// Copilot too, with the settings they share.
		API: []string{"/reader"}, Except: []string{"/reader/lookup", "/reader/translate", "/reader/speech", "/reader/voices", "/reader/models"},
		Pages: []string{"/reader", "/files/library"},
		Stops: []string{"Books are only downloaded from Files"},
	},
	{
		ID: "saved", Name: "Saved pages",
		API: []string{"/saved-pages"}, Pages: []string{"/files/saved"},
		Stops: []string{"People's own archives, and their connections, stay as they are"},
	},
	{
		// People's own Immich is a connection of theirs, used from Mail
		// and Notes too: it stays (Core).
		ID: "photos", Name: "Photos",
		API: []string{"/photos"}, Pages: []string{"/photos"},
		Stops: []string{"Pictures stay in Files, without the timeline"},
	},
	{
		ID: "notes", Name: "Notes",
		API: []string{"/notes"}, Pages: []string{"/notes"},
		Kinds: []string{"note"}, Home: []string{"notes"},
		Tools: []string{"append_note_page", "create_note_page"},
		Stops: []string{"Pages stay in Files as Markdown files, attachments beside them", "The web clipper stops"},
	},
	{
		ID: "references", Name: "References",
		API: []string{"/references", "/me/references", "/typst/bibliographies"}, Pages: []string{"/references"},
		Tools: []string{"add_to_collection", "create_collection", "list_reference_collections", "remove_from_collection", "save_references", "search_references"},
		Stops: []string{"No new citations in documents and notes; the ones there stay"},
	},
	{
		ID: "deck", Name: "Deck", Late: true,
		API: []string{"/deck"}, Pages: []string{"/deck"},
		Bell: []string{"deck"}, Home: []string{"deck"},
		Tools: []string{"change_card", "create_card", "read_board", "read_card", "search_deck"},
		Stops: []string{"No reminders for cards", "Cards leave Calendar and Tasks"},
	},
	{
		ID: "appointments", Name: "Appointments", Late: true, Needs: []string{"calendar"},
		API: []string{"/appointments"}, Pages: []string{"/appointments"}, Public: []string{"/p/book", "/p/booking", "/p/poll", "/p/zones"},
		Stops: []string{"Booking pages and polls say they are not available", "No reminders for appointments already booked; their events are kept"},
	},
	{
		ID: "tables", Name: "Tables",
		API: []string{"/tables", "/table-imports"}, Pages: []string{"/tables"},
		Scopes: []string{"table:"},
		Tools:  []string{"add_rows", "change_rows", "make_table", "read_table"},
		Stops:  []string{"Lists inside spaces stay"},
	},
	{
		ID: "forms", Name: "Forms", Needs: []string{"tables"},
		API: []string{"/forms"}, Pages: []string{"/forms"}, Public: []string{"/p/f"},
		Bell: []string{"forms"}, Tools: []string{"add_questions", "make_form", "read_form"},
		Stops: []string{"Forms already sent say they are not available"},
	},
	{
		ID: "teams", Name: "Teams",
		API: []string{"/teams"}, Pages: []string{"/teams"},
		Bell: []string{"team"}, Home: []string{"teams"},
		Stops: []string{"What is shared with a team stays shared; its members cannot be changed"},
	},
	{
		ID: "office", Name: "Office",
		// The spelling checker is used without the editor. The engine's own requests (/wopi) stay: a document
		// that is open can still be saved.
		API: []string{"/office", "/me/office"}, Except: []string{"/office/proofing"},
		Pages: []string{"/office"},
		Stops: []string{"Documents are only downloaded from Files, and no longer converted to PDF", "Documents open now can still be saved"},
	},
	{
		ID: "spaces", Name: "Spaces", Late: true,
		API:   []string{"/spaces", "/space-at", "/space-of-team", "/space-approvals", "/space-comments"},
		Pages: []string{"/spaces"}, Public: []string{"/p/s"},
		Bell: []string{"spaces"}, Scopes: []string{"site:"},
		Tools: []string{"edit_space_page", "read_space_page", "save_list_item", "search_spaces", "write_space_page"},
		Stops: []string{"Published spaces say they are not available", "The spaces' files stay in Files"},
	},
	{
		ID: "pdf", Name: "PDF and signing", Late: true, Parts: []string{"signing"},
		API: []string{"/pdf", "/pdf-fonts", "/signing", "/sign"}, Pages: []string{"/pdf", "/signing", "/files/to-sign"}, Public: []string{"/sign"},
		Bell: []string{"signing"}, Tools: []string{"fill_pdf_form", "read_pdf_form", "request_signatures"},
		Stops: []string{"PDFs open in the plain viewer", "Signing links already sent say they are not available"},
	},
	{
		ID: "passwords", Name: "Passwords",
		API: []string{"/passwords"}, Pages: []string{"/passwords"},
		Stops: []string{"Bitwarden's own apps, where they are allowed, go on"},
	},
}

// Core are the API's addresses that belong to no app: what every app
// stands on, and Administration. A new address joins an app or this list.
//
// Named as narrowly as they are used: a whole "/me" here would let a new
// module's addresses pass without saying what off means.
var Core = []string{
	"/me/app-passwords", "/me/backup-codes", "/me/backups", "/me/dav-profile", "/me/dictate", "/me/email", "/me/home", "/me/index",
	"/me/kerberos-link", "/me/member", "/me/mounts", "/me/notification-prefs", "/me/passkeys", "/me/password", "/me/profile", "/me/reader",
	"/me/security", "/me/sessions", "/me/share-settings", "/me/theming", "/me/timezone", "/me/totp", "/me/upload-folder", "/me/wipe",
	"/activity", "/admin", "/apps", "/auth", "/client-errors", "/crypt", "/dictate", "/documents", "/elink", "/events", "/files", "/home", "/immich",
	"/index", "/invite", "/mail-console", "/meeting-connections", "/mounts", "/native", "/notifications", "/people", "/pictures",
	"/pim/attendees", "/pim/collections", "/public", "/push", "/scim", "/search", "/security", "/server-contacts", "/server-invites", "/shares", "/sync", "/tags", "/theming",
	"/trash", "/typst", "/wopi",
}

// ByID is an app by its id.
func ByID(id string) (App, bool) {
	i := slices.IndexFunc(All, func(a App) bool { return a.ID == id })
	if i < 0 {
		return App{}, false
	}
	return All[i], true
}

// IDs are the ids of the apps that can be switched off.
func IDs() []string {
	var out []string
	for _, a := range All {
		if a.Always == "" {
			out = append(out, a.ID)
		}
	}
	return out
}

// Under says whether path is one of the roots or below it.
func Under(path string, roots []string) bool {
	return slices.ContainsFunc(roots, func(r string) bool {
		rest, ok := strings.CutPrefix(path, r)
		return ok && (rest == "" || strings.ContainsRune("/?#", rune(rest[0])))
	})
}

// OfAPI is the app an address under /api/v1 belongs to ("": none).
func OfAPI(path string) string {
	for _, a := range All {
		if Under(path, a.API) && !Under(path, a.Except) {
			return a.ID
		}
	}
	return ""
}

// OfPage is the app a link into the web app belongs to ("": none).
func OfPage(path string) string {
	for _, a := range All {
		if Under(path, a.Pages) || Under(path, a.Public) {
			return a.ID
		}
	}
	return ""
}

// OfPublic is the app a page for people outside belongs to ("": none).
func OfPublic(path string) string {
	for _, a := range All {
		if Under(path, a.Public) {
			return a.ID
		}
	}
	return ""
}

// OfDAV is the app a DAV address belongs to ("": none).
func OfDAV(path string) string {
	for _, a := range All {
		if Under(path, a.DAV) {
			return a.ID
		}
	}
	return ""
}

// OfCollection is the app a calendar store's collection belongs to: an
// address book is Contacts', a list that holds tasks only is Tasks', and
// every other calendar is Calendar's.
func OfCollection(addressBook, events bool) string {
	switch {
	case addressBook:
		return "contacts"
	case !events:
		return "tasks"
	}
	return "calendar"
}

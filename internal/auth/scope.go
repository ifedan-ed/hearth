package auth

import "hearth/internal/fault"

// What an app password opens (docs/mail-integration.md, section 6;
// decisions.md, "App passwords for mail").
//
// An app password has one scope, chosen when it is made and never
// changed, and every place that accepts app passwords says which use it
// is:
//
//	scope   files  calendars  mail
//	dav     yes    yes        no     "Files and DAV": WebDAV, the sync
//	                                 apps, the API as a device, CalDAV
//	                                 and CardDAV
//	mail    no     yes        yes    "Mail": a mail program through
//	                                 Hearth Mail, and the calendars and
//	                                 contacts the same phone account
//	                                 syncs (Hearth Mail's ActiveSync
//	                                 passes the phone's one password on
//	                                 to Hearth's CalDAV and CardDAV)
//
// So the password typed into a phone's mail account opens that person's
// mail, calendars and contacts and nothing else, and a password made
// for a sync client never reads mail. A password used where its scope
// does not reach is refused exactly as a wrong one is.

// The scopes, as stored in app_passwords.scope.
const (
	ScopeDAV  = "dav"
	ScopeMail = "mail"
)

// Use is what a request wants an app password for.
type Use int

const (
	// UseFiles: files over WebDAV, the sync API, the API as a device and
	// the sync apps' addresses (internal/ocs).
	UseFiles Use = iota
	// UseCalendars: calendars, tasks and contacts over CalDAV and CardDAV.
	UseCalendars
	// UseMail: a mail program's sign-in, asked by Hearth Mail
	// (internal/mailchannel).
	UseMail
)

// opens says whether an app password of this scope may be used so.
func opens(scope string, use Use) bool {
	switch scope {
	case ScopeDAV:
		return use == UseFiles || use == UseCalendars
	case ScopeMail:
		return use == UseMail || use == UseCalendars
	}
	return false
}

// errScope refuses a scope that is none of the two.
var errScope = fault.Invalid("scope", "Choose what the app password is for")

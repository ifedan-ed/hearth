package mail

import (
	"strings"
	"time"
)

// Share is what a share-by-mail invitation says.
type Share struct {
	// Sharer is the name of the person who shared.
	Sharer string
	// SharerEmail, when known, becomes Reply-To.
	SharerEmail string
	// Item is the file or folder's name; Folder says which it is.
	Item   string
	Folder bool
	// Link opens it.
	Link string
	// Expires, when set, is when the link stops working: the end of its
	// day in UTC, so its day is said in UTC.
	Expires *time.Time
	// Password says the link needs a password (sent separately, never here).
	Password bool
	// Note is the sharer's own message, if any.
	Note string
	// Guest: the mail goes to a guest, who signs in with a code mailed to
	// this address; the link opens the sign-in, then what is shared.
	Guest bool
	// Site is Hearth's address, for the footer.
	Site string
}

// Kind is "folder" or "file".
func (s Share) Kind() string {
	if s.Folder {
		return "folder"
	}
	return "file"
}

// ShareMessage writes the invitation to to: who shared what, their note,
// one button to open it, and in one muted line how it opens (a code, a
// password) and until when.
func ShareMessage(to string, s Share) (Message, error) {
	item := strings.TrimSpace(s.Item)
	var note []string
	if s.Guest {
		note = append(note, "You sign in with a code sent to this address; no password is needed.")
	}
	if s.Password {
		note = append(note, "It needs a password, which "+s.Sharer+" will give you.")
	}
	if s.Expires != nil {
		note = append(note, "The link works until "+s.Expires.UTC().Format("2 January 2006")+".")
	}
	l := Letter{Subject: s.Sharer + " shared " + item + " with you", Heading: s.Sharer + " shared a " + s.Kind() + " with you",
		Lead: item, Quote: strings.TrimSpace(s.Note), QuoteFrom: s.Sharer, Button: "Open the " + s.Kind(), URL: s.Link, Note: strings.Join(note, " "),
		Why: "You got this because " + s.Sharer + " shared it with this address.", Site: s.Site}
	m, err := l.Message(to)
	m.ReplyTo = s.SharerEmail
	return m, err
}

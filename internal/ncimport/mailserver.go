package ncimport

import "context"

// The mail server's calendars and address books. Hearth Mail's
// predecessor (inbuxa, and the Stalwart it came from) kept CalDAV and
// CardDAV of its own under /dav/cal/<account>/ and /dav/card/<account>/;
// Hearth Mail has none, so whatever an account kept there is moved into
// Hearth before the switch (Hearth Mail's docs/cutover.md). Read with the
// same client and readers as Nextcloud's: only the homes differ.

// mailServerHomes is the mail server's DAV tree.
var mailServerHomes = davHomes{
	calendars:    func(u string) string { return "/dav/cal/" + u + "/" },
	addressBooks: func(u string) string { return "/dav/card/" + u + "/" },
}

// mailServer is one mail account's calendars and address books; it has
// no notes and no files.
type mailServer struct{ n *nextcloud }

// NewMailServer is the Source for one account of the mail server (its
// user name is the address it signs in with).
func NewMailServer(c *Client) Source {
	return mailServer{n: &nextcloud{c: c, user: c.user, homes: mailServerHomes}}
}

func (m mailServer) ID() string { return "mailserver " + m.n.ID() }

func (m mailServer) Calendars() CollectionReader {
	return nonEmpty{davCollections{n: m.n, kind: kindCalendar}}
}

func (m mailServer) AddressBooks() CollectionReader {
	return nonEmpty{davCollections{n: m.n, kind: kindAddressBook}}
}

func (mailServer) Notes() NoteReader { return nil }
func (mailServer) Files() FileReader { return nil }

// nonEmpty leaves out the collections that hold nothing: the mail server
// made three calendars and up to five address books for every account,
// almost all of them empty, and they would only clutter Hearth.
type nonEmpty struct{ davCollections }

func (e nonEmpty) Collections(ctx context.Context) ([]Collection, []Left, error) {
	colls, left, err := e.davCollections.Collections(ctx)
	if err != nil {
		return nil, nil, err
	}
	var out []Collection
	for _, c := range colls {
		objs, err := e.Objects(ctx, c)
		if err != nil {
			return nil, nil, err
		}
		if len(objs) == 0 {
			left = append(left, Left{Name: c.Name, Reason: "empty"})
			continue
		}
		out = append(out, c)
	}
	return out, left, nil
}

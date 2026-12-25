package mail

// Event is what a calendar mail says about an event: an invitation, an
// update, a cancellation, a reply or a reminder.
type Event struct {
	// Kind: "request" (new), "update", "cancel", "reply", "reminder".
	Kind string
	// From is who it is from (the organizer, or the attendee replying);
	// FromEmail becomes Reply-To.
	From      string
	FromEmail string
	Title     string
	// When is the time in words, in the reader's zone where known
	// ("Tuesday 1 December 2026, 09:00 to 10:00 (Europe/Berlin)").
	When        string
	Location    string
	Description string
	// Answer, for a reply: "accepted", "declined", "tentatively accepted".
	Answer string
	// Accept, Tentative and Decline are answer links (external attendees).
	Accept, Tentative, Decline string
	// Link opens the event in Hearth (local readers).
	Link string
	// Calendar is the iCalendar text attached; Method its iTIP method.
	Calendar []byte
	Method   string
	// Site is Hearth's address, for the footer.
	Site string
}

// EventMessage writes a calendar mail to to: what happened as the
// heading, when and where as facts, the description quoted, and Accept
// as the button with Maybe and Decline beside it (an invitation to
// someone outside), or Open (a reader of Hearth's own).
func EventMessage(to string, e Event) (Message, error) {
	l := Letter{Facts: []Fact{{Label: "When", Value: e.When}}, Quote: e.Description, Site: e.Site}
	if e.Location != "" {
		l.Facts = append(l.Facts, Fact{Label: "Where", Value: e.Location})
	}
	switch e.Kind {
	case "request":
		l.Subject, l.Heading = "Invitation: "+e.Title, e.From+" invites you to "+e.Title
	case "update":
		l.Subject, l.Heading = "Changed: "+e.Title, e.From+" changed "+e.Title
	case "cancel":
		l.Subject, l.Heading = "Cancelled: "+e.Title, e.From+" cancelled "+e.Title
	case "reply":
		l.Subject, l.Heading = e.From+" "+e.Answer+": "+e.Title, e.From+" "+e.Answer+" "+e.Title
	default:
		l.Subject, l.Heading = "Reminder: "+e.Title, e.Title
		l.Lead = "A reminder you set."
	}
	switch {
	case e.Accept != "":
		l.Button, l.URL = "Accept", e.Accept
		l.Links = []Link{{Text: "Maybe", URL: e.Tentative}, {Text: "Decline", URL: e.Decline}}
		l.Why = "You got this because " + e.From + " invited this address."
	case e.Link != "":
		l.Button, l.URL = "Open in Calendar", e.Link
	}
	if l.Why == "" {
		switch e.Kind {
		case "reminder":
			l.Why = "You set this reminder in Hearth Suite."
		case "reply":
			l.Why = "You got this as the organizer."
		default:
			l.Why = "You got this as a guest of the event."
		}
	}
	m, err := l.Message(to)
	m.ReplyTo, m.Calendar, m.Method = e.FromEmail, e.Calendar, e.Method
	return m, err
}

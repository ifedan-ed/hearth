package formats

import (
	"fmt"
	"html"
	"strings"
	"time"
)

// HTML is a saved web page: a head with its title, the blocks as
// headings, paragraphs and a table, and some navigation around them that
// is not part of the content (as a real saved page has).
func HTML(m Meta, blocks []Block) []byte {
	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"en\"><head><meta charset=\"utf-8\"><title>" + html.EscapeString(m.Title) +
		"</title><style>body{font-family:sans-serif;max-width:48rem;margin:auto}</style></head><body>\n")
	b.WriteString("<nav><a href=\"/\">Home</a> | <a href=\"/about\">About</a></nav>\n<main>\n<h1>" + html.EscapeString(m.Title) + "</h1>\n")
	for _, bl := range blocks {
		switch bl.Kind {
		case "heading":
			b.WriteString("<h2>" + html.EscapeString(bl.Text) + "</h2>\n")
		case "table":
			b.WriteString("<table>\n")
			for i, r := range bl.Rows {
				tag := "td"
				if i == 0 {
					tag = "th"
				}
				b.WriteString("<tr>")
				for _, c := range r {
					b.WriteString("<" + tag + ">" + html.EscapeString(c) + "</" + tag + ">")
				}
				b.WriteString("</tr>\n")
			}
			b.WriteString("</table>\n")
		default:
			b.WriteString("<p>" + html.EscapeString(bl.Text) + "</p>\n")
		}
	}
	b.WriteString("</main>\n<footer>Saved " + m.Date.Format("2 January 2006") + "</footer>\n</body></html>\n")
	return []byte(b.String())
}

// Markdown is the blocks as Markdown (a note, a README).
func Markdown(title string, blocks []Block) []byte {
	var b strings.Builder
	if title != "" {
		b.WriteString("# " + title + "\n\n")
	}
	for _, bl := range blocks {
		switch bl.Kind {
		case "heading":
			b.WriteString("## " + bl.Text + "\n\n")
		case "table":
			for i, r := range bl.Rows {
				b.WriteString("| " + strings.Join(r, " | ") + " |\n")
				if i == 0 {
					b.WriteString("|" + strings.Repeat(" --- |", len(r)) + "\n")
				}
			}
			b.WriteString("\n")
		default:
			b.WriteString(bl.Text + "\n\n")
		}
	}
	return []byte(b.String())
}

// CSV is rows as comma-separated values, quoted where needed.
func CSV(rows [][]string) []byte {
	var b strings.Builder
	for _, r := range rows {
		for i, c := range r {
			if i > 0 {
				b.WriteString(",")
			}
			if strings.ContainsAny(c, ",\"\n") {
				c = `"` + strings.ReplaceAll(c, `"`, `""`) + `"`
			}
			b.WriteString(c)
		}
		b.WriteString("\r\n")
	}
	return []byte(b.String())
}

// Mail is one message.
type Mail struct {
	From, FromName string
	To             []string
	Subject        string
	Date           time.Time
	Body           string
	// MessageID is its Message-ID without the brackets.
	MessageID string
}

// EML is the message as RFC 5322 text, plain text in UTF-8.
func EML(m Mail) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s <%s>\r\n", m.FromName, m.From)
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(m.To, ", "))
	fmt.Fprintf(&b, "Subject: %s\r\n", m.Subject)
	fmt.Fprintf(&b, "Date: %s\r\n", m.Date.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s>\r\n", m.MessageID)
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	for _, l := range wrap(m.Body, 76) {
		b.WriteString(l + "\r\n")
	}
	return []byte(b.String())
}

// Event is one calendar event.
type Event struct {
	UID, Title, Location, Description string
	Start, End                        time.Time
}

// icsText escapes a property value.
func icsText(s string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\n", `\n`).Replace(s)
}

// ICS is a calendar of events (times in UTC).
func ICS(events []Event) []byte {
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Hearth//Evaluation corpus//EN\r\n")
	for _, e := range events {
		b.WriteString("BEGIN:VEVENT\r\n")
		fmt.Fprintf(&b, "UID:%s\r\nDTSTAMP:20260101T000000Z\r\n", e.UID)
		fmt.Fprintf(&b, "DTSTART:%s\r\nDTEND:%s\r\n", e.Start.UTC().Format("20060102T150405Z"), e.End.UTC().Format("20060102T150405Z"))
		fmt.Fprintf(&b, "SUMMARY:%s\r\n", icsText(e.Title))
		if e.Location != "" {
			fmt.Fprintf(&b, "LOCATION:%s\r\n", icsText(e.Location))
		}
		if e.Description != "" {
			fmt.Fprintf(&b, "DESCRIPTION:%s\r\n", icsText(e.Description))
		}
		b.WriteString("END:VEVENT\r\n")
	}
	b.WriteString("END:VCALENDAR\r\n")
	return []byte(b.String())
}

// Contact is one address book card.
type Contact struct {
	UID, Name, Org, Title, Email, Phone, Note string
}

// VCF is an address book of vCard 3.0 cards.
func VCF(cs []Contact) []byte {
	var b strings.Builder
	for _, c := range cs {
		first, last, _ := strings.Cut(c.Name, " ")
		b.WriteString("BEGIN:VCARD\r\nVERSION:3.0\r\n")
		fmt.Fprintf(&b, "UID:%s\r\nFN:%s\r\nN:%s;%s;;;\r\n", c.UID, icsText(c.Name), icsText(last), icsText(first))
		if c.Org != "" {
			fmt.Fprintf(&b, "ORG:%s\r\n", icsText(c.Org))
		}
		if c.Title != "" {
			fmt.Fprintf(&b, "TITLE:%s\r\n", icsText(c.Title))
		}
		if c.Email != "" {
			fmt.Fprintf(&b, "EMAIL;TYPE=WORK:%s\r\n", c.Email)
		}
		if c.Phone != "" {
			fmt.Fprintf(&b, "TEL;TYPE=WORK:%s\r\n", c.Phone)
		}
		if c.Note != "" {
			fmt.Fprintf(&b, "NOTE:%s\r\n", icsText(c.Note))
		}
		b.WriteString("END:VCARD\r\n")
	}
	return []byte(b.String())
}

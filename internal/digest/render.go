package digest

import (
	"strconv"
	"strings"
	"time"

	hmail "hearth/internal/mail"
)

// Render writes the report as a mail in Hearth's one mail design
// (mail.Letter): the week as the lead, what needs attention first, then
// each area's figures with the week's change and a link to its page. To
// is left for the sender to fill in.
func Render(r *Report) (hmail.Message, error) {
	var status string
	switch n := len(r.Attention); n {
	case 0:
		status = "Nothing needs your attention"
	case 1:
		status = "1 thing needs your attention"
	default:
		status = strconv.Itoa(n) + " things need your attention"
	}
	subject := r.Instance + " weekly summary: " + strings.ToLower(status[:1]) + status[1:]
	lead := period(r.Since, r.Until, r.Zone)
	if r.Preview {
		subject = "Preview: " + subject
		lead += ". A preview: the seven days up to now."
	}
	attention := hmail.Section{Title: "Needs your attention", Empty: "Nothing needs your attention."}
	for _, it := range r.Attention {
		f := hmail.Fact{Value: it.Title, Detail: it.Detail}
		if it.Link != "" {
			f.URL = r.Origin + it.Link
		}
		attention.Facts = append(attention.Facts, f)
	}
	l := hmail.Letter{Subject: subject, Preheader: status + ".", Heading: "Weekly summary", Lead: lead,
		Sections: []hmail.Section{attention}, Links: []hmail.Link{{Text: "Change or switch off", URL: r.Origin + "/admin/digest"}},
		Why: "Sent every week to the admins of " + r.Instance + ".", Site: r.Origin}
	for _, s := range r.Sections {
		sec := hmail.Section{Title: s.Title, Link: &hmail.Link{Text: s.LinkText, URL: r.Origin + s.Link}}
		for _, row := range s.Rows {
			f := hmail.Fact{Label: row.Label, Value: row.Value}
			if row.Change != "" {
				f.Detail = row.Change + " on the week"
			}
			sec.Facts = append(sec.Facts, f)
		}
		l.Sections = append(l.Sections, sec)
	}
	return l.Message("")
}

// period is the week in words, in the summary's time zone:
// "17 to 24 November 2026".
func period(since, until time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	a, b := since.In(loc), until.In(loc)
	switch {
	case a.Year() != b.Year():
		return a.Format("2 January 2006") + " to " + b.Format("2 January 2006")
	case a.Month() != b.Month():
		return a.Format("2 January") + " to " + b.Format("2 January 2006")
	}
	return strconv.Itoa(a.Day()) + " to " + b.Format("2 January 2006")
}

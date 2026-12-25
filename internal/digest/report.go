package digest

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"hearth/internal/mail"
)

// Report is one summary, ready to render: the attention items, then the
// sections of figures.
type Report struct {
	Instance string
	Origin   string
	Since    time.Time
	Until    time.Time
	Zone     *time.Location
	// Preview marks a summary sent from "send a preview".
	Preview   bool
	Attention []Item
	Sections  []Section
	// Figures are the numbers the sections were made from.
	Figures Figures
}

// Section is one area's figures and the page to open.
type Section struct {
	Title    string
	Rows     []Row
	Link     string
	LinkText string
}

// Row is one figure: a label, its value and, where known, the change from
// a week before.
type Row struct {
	Label, Value, Change string
}

// Build measures the week [since, until) and makes the report.
func (s *Service) Build(ctx context.Context, since, until time.Time, loc *time.Location, preview bool) (*Report, error) {
	f, err := s.figures(ctx, since, until)
	if err != nil {
		return nil, err
	}
	items, notes, err := s.attention(ctx, since, until)
	if err != nil {
		return nil, err
	}
	name := "Hearth"
	if s.d.Instance != nil {
		name = s.d.Instance(ctx)
	}
	return &Report{Instance: mail.Suite(name), Origin: strings.TrimRight(s.d.Origin, "/"), Since: since, Until: until, Zone: loc,
		Preview: preview, Attention: items, Sections: sections(f, notes, until), Figures: f}, nil
}

const (
	adminText = "Open in Administration"
)

// sections lays the figures out, area by area.
func sections(f Figures, notes []string, until time.Time) []Section {
	p, fi, sh, sy := f.People, f.Files, f.Sharing, f.System
	out := []Section{
		{Title: "People", Link: "/admin/users", LinkText: adminText, Rows: []Row{
			{"Accounts", Num(p.Accounts) + guests(p.Guests), changeNum(p.AccountsChange)},
			{"Sign-ins", Num(p.SignIns) + signedInBy(p.PeopleSignedIn, p.DeletedSignedIn), ""},
			{"Failed sign-ins", Num(p.FailedSignIns), ""},
			{"Accounts locked out", Num(p.LockedOut) + otherNames(p.NamesLockedOut), ""},
			{"New app passwords", Num(p.AppPasswords), ""},
			{"New passkeys", Num(p.Passkeys), ""},
			{"New phones", Num(p.Devices), ""},
		}},
		{Title: "Files", Link: "/admin/users", LinkText: adminText, Rows: []Row{
			{"Storage used", Bytes(fi.StorageBytes), changeBytes(fi.StorageChange)},
			{"Files added", Num(fi.FilesAdded), ""},
			{"Public links created", Num(fi.LinksCreated), ""},
			{"Links expiring in the next 7 days", Num(fi.LinksExpiring), ""},
		}},
		{Title: "Sharing and Spaces", Link: "/spaces", LinkText: "Open Spaces", Rows: []Row{
			{"Shared with people, groups and teams", Num(sh.Internal), ""},
			{"Shared by mail", Num(sh.ByMail), ""},
			{"Shared with other servers", Num(sh.Federated), ""},
			{"Spaces made", Num(sh.SpacesMade), ""},
			{"Pages published", Num(sh.PagesPublished), ""},
			{"Pages edited", Num(sh.PagesEdited), ""},
		}},
		{Title: "Calendar", Link: "/calendar", LinkText: "Open Calendar", Rows: []Row{
			{"Events added", Num(f.Calendar.Added), ""},
			{"Events changed", Num(f.Calendar.Changed), ""},
		}},
		{Title: "Notes", Link: "/notes", LinkText: "Open Notes", Rows: []Row{
			{"Pages made", Num(f.Notes.Created), ""},
			{"Pages edited", Num(f.Notes.Edited), ""},
		}},
		{Title: "Copilot", Link: "/admin/copilot", LinkText: adminText, Rows: []Row{
			{"Questions asked", Num(f.Copilot.Questions) + by(f.Copilot.People), ""},
			{"Chats started", Num(f.Copilot.Chats), ""},
			{"Actions confirmed", Num(f.Copilot.Actions), ""},
		}},
	}
	sys := Section{Title: "System", Link: "/admin/jobs", LinkText: adminText}
	if len(sy.Instances) == 0 {
		sys.Rows = append(sys.Rows, Row{"Version", "No running instance reported in the last 15 minutes", ""})
	}
	for i, in := range sy.Instances {
		label := "Version"
		if len(sy.Instances) > 1 {
			label = fmt.Sprintf("Instance %d", i+1)
		}
		sys.Rows = append(sys.Rows, Row{label, shortRelease(in.Release) + ", up " + uptime(until.Sub(in.Started)), ""})
	}
	sys.Rows = append(sys.Rows, Row{"Database", Bytes(sy.DatabaseBytes), ""})
	if len(sy.Slowest) == 0 {
		sys.Rows = append(sys.Rows, Row{"Slowest requests", "Too few requests to tell", ""})
	}
	for i, r := range sy.Slowest {
		label := ""
		if i == 0 {
			label = "Slowest requests"
		}
		sys.Rows = append(sys.Rows, Row{label, fmt.Sprintf("%s %s: 95%% within %s, mean %s (%s)", r.Method, r.Route, ms(r.P95MS), ms(r.MeanMS),
			count(r.N, "request", "requests")), ""})
	}
	for i, n := range notes {
		label := ""
		if i == 0 {
			label = "Not checked"
		}
		sys.Rows = append(sys.Rows, Row{label, n, ""})
	}
	return append(out, sys)
}

// by names how many people did it, when anyone did.
func by(people int64) string {
	if people == 0 {
		return ""
	}
	return " by " + count(people, "person", "people")
}

// signedInBy names who signed in: people (accounts that still exist) and
// accounts deleted since, apart, so temporary accounts never read as
// people.
func signedInBy(people, deleted int64) string {
	if deleted == 0 {
		return by(people)
	}
	gone := count(deleted, "account", "accounts") + " since deleted"
	if people == 0 {
		return " by " + gone
	}
	return by(people) + " and " + gone
}

// otherNames is the names held back that are no account, when any were.
func otherNames(n int64) string {
	if n == 0 {
		return ""
	}
	return " (and " + count(n, "name that is no account", "names that are no account") + ")"
}

func guests(n int64) string {
	if n == 0 {
		return ""
	}
	return " (" + count(n, "guest", "guests") + ")"
}

// Num writes a count with thousands separated: 12,345.
func Num(n int64) string {
	s := fmt.Sprint(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// Bytes writes a size in the units Hearth's screens use (1 KB = 1024).
func Bytes(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB", "PB"}
	f := math.Abs(float64(n))
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	sign := ""
	if n < 0 {
		sign = "-"
	}
	if i == 0 || f >= 100 {
		return fmt.Sprintf("%s%.0f %s", sign, f, units[i])
	}
	return fmt.Sprintf("%s%.1f %s", sign, f, units[i])
}

func changeNum(c *int64) string {
	switch {
	case c == nil:
		return ""
	case *c == 0:
		return "no change"
	case *c > 0:
		return "+" + Num(*c)
	}
	return "−" + Num(-*c)
}

func changeBytes(c *int64) string {
	switch {
	case c == nil:
		return ""
	case *c == 0:
		return "no change"
	case *c > 0:
		return "+" + Bytes(*c)
	}
	return "−" + Bytes(-*c)
}

func ms(v float64) string {
	switch {
	case math.IsInf(v, 1):
		return "more than 10 s"
	case v >= 1000:
		return fmt.Sprintf("%.1f s", v/1000)
	}
	return fmt.Sprintf("%.0f ms", v)
}

func uptime(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < time.Hour:
		return count(int64(d/time.Minute), "minute", "minutes")
	case d < 48*time.Hour:
		return count(int64(d/time.Hour), "hour", "hours")
	}
	return count(int64(d/(24*time.Hour)), "day", "days")
}

// shortRelease shortens a commit hash to 12 characters; other names stay.
func shortRelease(r string) string {
	if len(r) == 40 && strings.Trim(r, "0123456789abcdef") == "" {
		return r[:12]
	}
	return r
}

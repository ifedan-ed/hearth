package corpus

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	F "hearth/scripts/copilot-eval/formats"
)

// The other apps' documents: Notes pages, mail, events, contacts, tasks,
// and three sites with pages and lists. Titles (subjects, event and task
// titles, contact names, page titles) are unique within their kind, so a
// result is matched to its document by title.

// notes: Notes pages in two notebooks (imported as Markdown).
func (b *build) notes() {
	g := b.g
	sections := map[string][]string{"Work": {"Meetings", "Projects", "Ideas"}, "Home": {"Recipes", "Garden", "Travel"}}
	topics := map[string][]string{
		"Meetings": {"Weekly sync", "Supplier call", "One to one", "Planning session", "Retrospective"},
		"Projects": {"Warehouse move", "New label printer", "Returns process", "Website refresh", "Calibration lab"},
		"Ideas":    {"Faster quotes", "Fewer spreadsheets", "Better onboarding", "Customer portal", "Spare parts kits"},
		"Recipes":  {"Lentil soup", "Rye bread", "Plum cake", "Chickpea curry", "Oat biscuits"},
		"Garden":   {"Seed order", "Pruning plan", "Compost notes", "Pond pump", "Greenhouse"},
		"Travel":   {"Lisbon trip", "Lake District walk", "Rail passes", "Packing", "Ferry times"},
	}
	offered := 0
	i := 0
	for _, nb := range []string{"Work", "Home"} {
		for _, sec := range sections[nb] {
			for k := range 13 {
				title := g.unique(func() string { return fmt.Sprintf("%s %d", pick(g, topics[sec]), g.between(1, 40)) })
				d := &Doc{ID: fmt.Sprintf("note-%02d", i), Kind: "note", Owner: Ada, Path: nb + "/" + sec + "/" + title, Title: title, Format: "md", Date: g.day()}
				secret := fmt.Sprintf("%d", g.between(100, 9999))
				d.Blocks = []F.Block{F.Para(g.paragraph(3)), F.Para("Keep in mind: the number to remember is " + secret + "."), F.Para(g.paragraph(2))}
				b.add(d)
				if k == 4 && offered < 3 && (sec == "Projects" || sec == "Garden" || sec == "Travel") {
					offered++
					b.offer(Question{Category: "name", Question: "What is the number to remember in my note \"" + title + "\"?", Query: title,
						Gold: []string{d.ID}, Facts: facts(secret), Trap: "a Notes page, found by its title"})
				}
				i++
			}
		}
	}
}

// mail: Ada's mailbox: dispatch notices (tracking numbers asked about
// exactly), colleagues' messages, newsletters and the clinic board's
// mail.
func (b *build) mail() {
	g := b.g
	offered := 0
	for i := range 500 {
		date := g.day()
		var m F.Mail
		switch {
		case i%5 == 0:
			s := pick(g, suppliers)
			order := g.unique(func() string { return strconv.Itoa(g.between(10000, 99999)) })
			track := g.unique(func() string { return fmt.Sprintf("NGC-%04d-%04d", g.between(1000, 9999), g.between(1000, 9999)) })
			m = F.Mail{From: "dispatch@" + s.domain, FromName: s.name + " dispatch", Subject: "Dispatch notice: your order " + order,
				Body: "Your order " + order + " left our warehouse on " + longDate(date) + ". Northgate Couriers will deliver it; the consignment tracking number is " + track + ". " + g.paragraph(2)}
			if i%45 == 10 && offered < 5 {
				offered++
				b.offer(Question{Category: "exact", Question: "Which of our orders is consignment " + track + " for?", Query: track,
					Gold: []string{fmt.Sprintf("mail-%03d", i)}, Facts: facts(order), Trap: "a tracking number only in a mail's body; dispatch notices all look alike"})
			}
		case i%5 == 1:
			n := g.unique(func() string { return strconv.Itoa(g.between(100, 999)) })
			m = F.Mail{From: "digest@larkfield.test", FromName: "Larkfield digest", Subject: "Larkfield weekly digest no. " + n, Body: g.paragraph(4) + "\n\n" + g.paragraph(3)}
		case i%5 == 2:
			who := g.person()
			subj := g.unique(func() string {
				return pick(g, []string{"Stocktake plan", "Rota change", "Visitor next week", "Van booking", "Training dates", "Printer again", "Quote follow-up"}) +
					" for " + pick(g, sitesOf) + ", " + months[g.n(12)]
			})
			m = F.Mail{From: strings.ToLower(strings.ReplaceAll(strings.Fields(who)[0], " ", "")) + "@larkfield.test", FromName: who, Subject: subj, Body: "Hi Ada,\n\n" + g.paragraph(3) + "\n\n" + who}
		case i%5 == 3:
			subj := g.unique(func() string {
				return fmt.Sprintf("Brookside board paper %d: %s", g.between(1, 400), pick(g, []string{"finance report", "volunteer rota", "fundraising", "premises", "clinical audit", "minutes"}))
			})
			m = F.Mail{From: "secretary@brookside-clinic.test", FromName: "Brookside clinic secretary", Subject: subj, Body: "Dear trustees,\n\n" + g.paragraph(4)}
		default:
			c := pick(g, customers)
			subj := g.unique(func() string {
				return pick(g, []string{"Question about", "Feedback on", "Service visit for", "Invoice query on", "Training request for"}) + " " + pick(g, products).name + " at " + c + " (" + months[g.n(12)] + ")"
			})
			m = F.Mail{From: "office@" + strings.ToLower(strings.ReplaceAll(c, " ", "-")) + ".example.org", FromName: c, Subject: subj, Body: "Hello,\n\n" + g.paragraph(3)}
		}
		m.To, m.Date = []string{"ada.marsh@larkfield.test"}, date
		m.MessageID = fmt.Sprintf("corpus-mail-%03d@larkfield.test", i)
		d := &Doc{ID: fmt.Sprintf("mail-%03d", i), Kind: "mail", Owner: Ada, Title: m.Subject, Format: "eml", Date: date, People: []string{m.FromName},
			Fields: map[string]string{"from": m.From}, Mail: &m, Text: mailText(m)}
		b.add(d)
	}
}

// pim: Ada's events (rooms asked about exactly), contacts (telephone
// numbers asked about exactly) and tasks (ticket numbers inside their
// notes).
func (b *build) pim() {
	g := b.g
	offered := 0
	for i := range 80 {
		start := g.day()
		room := g.unique(func() string { return fmt.Sprintf("%c%d.%02d", 'A'+g.n(5), g.between(1, 4), g.between(1, 30)) })
		title := g.unique(func() string {
			return pick(g, []string{"Supplier review", "Site walk", "Quarterly planning", "Customer visit", "Training", "Board call", "Audit prep"}) + ": " +
				pick(g, append(append([]string{}, customers...), sitesOf...))
		})
		e := F.Event{UID: fmt.Sprintf("corpus-event-%03d@larkfield.test", i), Title: title, Location: "Room " + room + ", " + pick(g, sitesOf),
			Description: g.paragraph(2), Start: start, End: start.Add(time.Duration(30+g.n(4)*30) * time.Minute)}
		d := &Doc{ID: fmt.Sprintf("event-%02d", i), Kind: "event", Owner: Ada, Title: title, Format: "ics", Date: start, Event: &e,
			Fields: map[string]string{"start": start.Format(time.RFC3339), "location": e.Location}, Text: eventText(title, start, e.Location, e.Description)}
		b.add(d)
		if i%30 == 11 && offered < 2 {
			offered++
			b.offer(Question{Category: "exact", Question: "Which meeting is booked in room " + room + ", and when?", Query: room, Gold: []string{d.ID},
				Facts: facts(title, dateFacts(start))})
		}
	}
	offered = 0
	for i := range 70 {
		name := g.unique(g.person)
		phone := g.unique(func() string { return fmt.Sprintf("020 7946 0%03d", g.n(1000)) })
		org := pick(g, append(append([]string{}, customers...), "Larkfield Instruments", "Brookside Family Clinic"))
		c := F.Contact{UID: fmt.Sprintf("corpus-contact-%02d", i), Name: name, Org: org, Title: pick(g, []string{"Buyer", "Lab manager", "Engineer", "Director", "Practice nurse", "Accounts"}),
			Email: strings.ToLower(strings.ReplaceAll(name, " ", ".")) + "@" + strings.ToLower(strings.ReplaceAll(org, " ", "-")) + ".example.org", Phone: phone}
		d := &Doc{ID: fmt.Sprintf("contact-%02d", i), Kind: "contact", Owner: Ada, Title: name, Format: "vcf", Date: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Card: &c,
			Fields: map[string]string{"org": org, "phone": phone, "email": c.Email}, Text: name + "\n" + c.Title + ", " + org + "\n" + phone + "\n" + c.Email + "\n"}
		b.add(d)
		if i%25 == 8 && offered < 3 {
			offered++
			b.offer(Question{Category: "exact", Question: "Whose telephone number is " + phone + ", and which organisation are they with?", Query: phone,
				Gold: []string{d.ID}, Facts: facts(name, org)})
		}
	}
	offered = 0
	for i := range 50 {
		ticket := g.unique(func() string { return fmt.Sprintf("IT-%04d", g.between(1000, 9999)) })
		title := g.unique(func() string {
			return pick(g, []string{"Chase", "Fix", "Order", "Book", "Renew", "Check", "Send"}) + " " + pick(g, objects)[4:] + " at " + pick(g, sitesOf)
		})
		due := g.day()
		d := &Doc{ID: fmt.Sprintf("task-%02d", i), Kind: "task", Owner: Ada, Title: title, Format: "task", Date: due,
			Fields: map[string]string{"due": due.Format("2006-01-02"), "description": "Logged as ticket " + ticket + ". " + g.sentence()}}
		d.Text = title + "\n" + d.Fields["description"] + "\n"
		b.add(d)
		if i%20 == 13 && offered < 2 {
			offered++
			b.offer(Question{Category: "exact", Question: "Which of my tasks is about ticket " + ticket + "?", Query: ticket, Gold: []string{d.ID},
				Facts: facts(title), Trap: "the ticket number is in the task's notes, not its title"})
		}
	}
}

// Site slugs.
const (
	SiteIntranet = "larkfield-intranet"
	SiteClinic   = "brookside-staff"
	SiteBoard    = "executive-board"
)

// SiteTitles are the sites' titles by slug.
var SiteTitles = map[string]string{SiteIntranet: "Larkfield Intranet", SiteClinic: "Brookside Staff", SiteBoard: "Executive Board"}

// sites: pages and an equipment register (asset tags asked about
// exactly) on the intranet (Ada's own site) and the clinic's staff site
// (Ben's, Ada a reader). The board's site is in needles.go (probes).
func (b *build) sites() {
	g := b.g
	pageTopics := []string{"Holiday rota", "How to book a meeting room", "Parking", "New starters", "IT help", "Fire marshals", "Canteen menu",
		"Sports club", "Charity day", "Car share", "Uniform", "First aiders", "Building works", "Recycling", "Lost property", "Opening hours"}
	offered, itemsOffered := 0, 0
	for _, slug := range []string{SiteIntranet, SiteClinic} {
		owner := "site:" + slug
		for k := range 22 {
			title := g.unique(func() string {
				return pick(g, pageTopics) + " " + strconv.Itoa(2025+g.n(2)) + " " + pick(g, []string{"update", "guide", "notes", "FAQ", "news"})
			})
			contact := g.person()
			d := &Doc{ID: fmt.Sprintf("page-%s-%02d", slug[:4], k), Kind: "page", Owner: owner, Title: title, Format: "page", Date: g.day(), People: []string{contact},
				Blocks: []F.Block{F.Para(g.paragraph(4)), F.Para("Questions to " + contact + "."), F.Para(g.paragraph(3))}}
			b.add(d)
			if k%10 == 3 && offered < 2 && slug == SiteIntranet {
				offered++
				b.offer(Question{Category: "name", Question: "Who should questions about the intranet page \"" + title + "\" go to?", Query: title,
					Gold: []string{d.ID}, Facts: facts(contact), Trap: "a site page, found by its title"})
			}
		}
		for k := range 20 {
			tag := g.unique(func() string { return fmt.Sprintf("AT-%05d", g.between(1000, 99999)) })
			item := g.unique(func() string { return pick(g, products).name + " #" + strconv.Itoa(g.between(1, 60)) })
			where := pick(g, sitesOf) + ", " + pick(g, []string{"lab 1", "lab 2", "stores", "workshop", "loan cupboard"})
			d := &Doc{ID: fmt.Sprintf("item-%s-%02d", slug[:4], k), Kind: "item", Owner: owner, Path: "Equipment register", Title: item, Format: "item",
				Date: g.day(), Fields: map[string]string{"details": "Asset tag " + tag + ". Kept at " + where + "."}}
			d.Text = item + "\n" + d.Fields["details"] + "\n"
			b.add(d)
			if k%7 == 2 && itemsOffered < 3 {
				itemsOffered++
				b.offer(Question{Category: "exact", Question: "Which instrument has asset tag " + tag + ", and where is it kept?", Query: tag, Gold: []string{d.ID},
					Facts: facts(item, strings.SplitN(where, ",", 2)[0]), Trap: "an asset tag in a site list's details column"})
			}
		}
	}
}

// mailText is a message as a reader sees it: who from, the subject, the
// body.
func mailText(m F.Mail) string {
	return "From: " + m.FromName + " <" + m.From + ">\nSubject: " + m.Subject + "\n\n" + m.Body + "\n"
}

// eventText is an event as a calendar shows it.
func eventText(title string, start time.Time, location, desc string) string {
	return title + "\n" + start.Format("Monday 2 January 2006, 15:04") + "\n" + location + "\n" + desc + "\n"
}

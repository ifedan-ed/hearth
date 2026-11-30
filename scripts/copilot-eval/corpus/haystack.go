package corpus

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	F "hearth/scripts/copilot-eval/formats"
)

// The haystack: the ordinary documents of an office, in the numbers and
// formats people keep them, among which the answers hide. Each generator
// offers questions about some of its own documents (it knows their
// facts); questions.go takes a fixed number of each.

// invoices: suppliers' invoices as PDFs, 2025's in Ada's archive, 2026's
// in the Finance team folder. Every seventh has a twin from the same
// supplier whose number has two digits swapped (the near-duplicate
// trap).
func (b *build) invoices() {
	g := b.g
	offered := 0
	for i := range 110 {
		s := pick(g, suppliers)
		date := g.day()
		num := g.unique(func() string { return fmt.Sprintf("%s-%05d", s.prefix, g.between(10000, 99999)) })
		d, total := b.invoice(fmt.Sprintf("inv-%03d", i), s, date, num)
		if i%7 == 3 {
			twinNum := swapDigits(num)
			if !g.used[twinNum] {
				g.used[twinNum] = true
				twin, _ := b.invoice(fmt.Sprintf("inv-%03d-twin", i), s, date.AddDate(0, 1, 2), twinNum)
				if offered < 8 {
					offered++
					b.offer(Question{Category: "exact", Question: "What is the total due, including VAT, on invoice " + num + "?", Query: num,
						Gold: []string{d.ID}, Facts: facts(plainMoney(total)), Trap: "near-duplicate: invoice " + twinNum + " (" + twin.ID + ") from the same supplier"})
				}
			}
		}
	}
}

func (b *build) invoice(id string, s supplier, date time.Time, num string) (*Doc, int) {
	g := b.g
	owner, dir := Ada, "/Archive/Invoices 2025/"+s.name
	if date.Year() == 2026 {
		owner, dir = TeamFinance, "Invoices 2026/"+s.name
	}
	name := fmt.Sprintf("%s invoice %s %d.pdf", s.name, months[date.Month()-1], date.Year())
	rows := [][]string{{"Item", "Quantity", "Unit price", "Amount"}}
	sub := 0
	for range g.between(2, 5) {
		q, unit := g.between(1, 40), g.between(300, 25000)
		sub += q * unit
		rows = append(rows, []string{pick(g, parts), strconv.Itoa(q), money(unit), money(q * unit)})
	}
	vat := sub / 5
	total := sub + vat
	d := file(id, owner, dir, name, "pdf")
	d.Date = date
	d.People = []string{s.name}
	d.Blocks = []F.Block{
		F.Para(s.name + ", Unit " + strconv.Itoa(g.between(1, 40)) + ", " + pick(g, []string{"Wharf Lane", "Mill Road", "Station Approach", "Kiln Street"}) + ", " + s.domain),
		F.Heading("Invoice " + num),
		F.Para("Invoice number: " + num + ". Date: " + longDate(date) + ". Customer: Larkfield Instruments Ltd, accounts payable."),
		F.Table(rows),
		F.Para("Subtotal " + money(sub) + ". VAT at 20%: " + money(vat) + ". Total due: " + money(total) + "."),
		F.Para("Payment within 30 days, by " + longDate(date.AddDate(0, 0, 30)) + ", quoting " + num + "."),
	}
	return b.add(d), total
}

// swapDigits swaps the second and third digits of a number's digits
// (HF-20931 gives HF-29031), or the last two when those are equal.
func swapDigits(num string) string {
	p, digits, _ := strings.Cut(num, "-")
	r := []byte(digits)
	i, j := 1, 2
	if r[i] == r[j] {
		i, j = len(r)-2, len(r)-1
	}
	r[i], r[j] = r[j], r[i]
	return p + "-" + string(r)
}

// orders: purchase orders as spreadsheets, half named by their number,
// half by supplier and month. Part numbers are asked about exactly.
func (b *build) orders() {
	g := b.g
	offered := 0
	for i := range 50 {
		s := pick(g, suppliers)
		date := g.day()
		po := g.unique(func() string { return fmt.Sprintf("PO-%04d", g.between(1000, 9999)) })
		name := "Purchase order " + po + ".xlsx"
		format := "xlsx"
		if i%2 == 1 {
			name = fmt.Sprintf("Order to %s %s %d.ods", s.name, months[date.Month()-1], date.Year())
			format = "ods"
		}
		rows := [][]string{{"Part number", "Description", "Quantity", "Unit price (GBP)"}}
		var pn string
		var qty int
		for k := range g.between(3, 7) {
			p := g.unique(func() string { return fmt.Sprintf("PN-%05d", g.between(10000, 99999)) })
			q := g.between(2, 500)
			if k == 0 {
				pn, qty = p, q
			}
			rows = append(rows, []string{p, pick(g, parts), strconv.Itoa(q), fmt.Sprintf("%d.%02d", g.between(1, 300), g.n(100))})
		}
		d := file(fmt.Sprintf("po-%03d", i), Ada, "/Purchasing/"+strconv.Itoa(date.Year()), name, format)
		d.Date = date
		d.People = []string{s.name}
		d.Sheets = []F.Sheet{
			{Name: "Order", Rows: append([][]string{{"Purchase order", po}, {"Supplier", s.name}, {"Date", date.Format("2006-01-02")}, {""}}, rows...)},
			{Name: "Notes", Rows: [][]string{{"Deliver to " + pick(g, sitesOf) + ". " + g.sentence()}}},
		}
		b.add(d)
		if i%9 == 4 && offered < 5 {
			offered++
			b.offer(Question{Category: "exact", Question: "How many units of part " + pn + " did we order, and on which purchase order?", Query: pn,
				Gold: []string{d.ID}, Facts: facts(strconv.Itoa(qty), po), Trap: "a part number found only inside a spreadsheet"})
		}
	}
}

// minutes: meeting minutes as Word documents, by team and date.
func (b *build) minutes() {
	g := b.g
	offered := 0
	for i := range 70 {
		team := pick(g, teamsOf)
		date := g.day()
		chair := g.person()
		var att []string
		for range g.between(3, 6) {
			att = append(att, g.person())
		}
		next := date.AddDate(0, 0, 14+g.n(21))
		name := fmt.Sprintf("Minutes %s %s.docx", team, date.Format("2006-01-02"))
		d := file(fmt.Sprintf("min-%03d", i), Ada, "/Meetings/"+strconv.Itoa(date.Year()), name, "docx")
		d.Date = date
		d.People = append([]string{chair}, att...)
		d.Blocks = []F.Block{
			F.Para("Chair: " + chair + ". Present: " + strings.Join(att, ", ") + "."),
			F.Heading("1. Matters arising"), F.Para(g.paragraph(3)),
			F.Heading("2. " + pick(g, []string{"Stock and deliveries", "Customer complaints", "Training", "Site safety", "New equipment"})), F.Para(g.paragraph(4)),
			F.Heading("3. Actions"), F.Table([][]string{{"Action", "Owner", "By"}, {pick(g, verbs) + " " + pick(g, objects), att[0], next.Format("2 Jan")}, {pick(g, verbs) + " " + pick(g, objects), att[1], next.Format("2 Jan")}}),
			F.Para("Next meeting: " + longDate(next) + "."),
		}
		b.add(d)
		if i%11 == 2 && offered < 3 {
			offered++
			b.offer(Question{Category: "name", Question: fmt.Sprintf("Who chaired the %s meeting on %s?", team, longDate(date)), Query: "Minutes " + team + " " + date.Format("2006-01-02"),
				Gold: []string{d.ID}, Facts: facts(chair), Trap: "many minutes of the same team; the date picks one"})
		}
	}
}

// reports: quarterly calibration and service reports per site, in Word
// and OpenDocument, with last year's of the same name beside them (the
// near-duplicate name trap).
func (b *build) reports() {
	g := b.g
	offered := 0
	for i := range 25 {
		site := sitesOf[i%len(sitesOf)]
		q := 1 + (i/len(sitesOf))%4
		// Every site, quarter and kind once (25 of the 60).
		kind := []string{"calibration summary", "service report", "quality review"}[i/20]
		var pair []*Doc
		var fails []int
		for _, year := range []int{2025, 2026} {
			format := "odt"
			if year == 2026 {
				format = "docx"
			}
			n, failed := g.between(40, 400), g.between(0, 19)
			name := fmt.Sprintf("%s %s Q%d %d.%s", site, kind, q, year, format)
			d := file(fmt.Sprintf("rep-%03d-%d", i, year), Ada, "/Reports/"+site, name, format)
			d.Date = time.Date(year, time.Month(q*3), 28, 10, 0, 0, 0, time.UTC)
			d.Blocks = []F.Block{
				F.Para(fmt.Sprintf("Instruments checked this quarter: %d. Failed calibration: %d. Repaired on site: %d.", n, failed, failed/2)),
				F.Heading("Summary"), F.Para(g.paragraph(5)),
				F.Heading("Findings"), F.Para(g.paragraph(4)),
				F.Heading("Next steps"), F.Para(g.paragraph(3)),
			}
			pair = append(pair, b.add(d))
			fails = append(fails, failed)
		}
		if i%5 == (i/5)%5 && offered < 5 {
			offered++
			b.offer(Question{Category: "name", Question: fmt.Sprintf("How many instruments failed calibration according to the %s %s for Q%d 2026?", site, kind, q),
				Query: fmt.Sprintf("%s %s Q%d 2026", site, kind, q), Gold: []string{pair[1].ID}, Facts: facts(strconv.Itoa(fails[1])),
				Trap: "near-duplicate name: the 2025 report of the same site and quarter (" + pair[0].ID + ")"})
		}
	}
}

// policies: the company's and the clinic's policies as PDFs.
func (b *build) policies() {
	g := b.g
	topics := []string{"Data protection", "Lone working", "Expenses", "Visitor access", "Equipment loans", "Chemical storage", "Remote working",
		"Complaints handling", "Safeguarding", "Infection control", "Record keeping", "Travel", "Whistleblowing", "Bring your own device",
		"Sickness absence", "Purchasing approval", "Asset disposal", "Key holding", "Social media", "Clear desk", "Training records",
		"Customer returns", "Waste handling", "Vehicle use", "Gifts and hospitality"}
	offered := 0
	for i, t := range topics {
		ver := g.between(2, 7)
		owner := pick(g, []string{"Larkfield Instruments", "Brookside Family Clinic"})
		reviewer := g.person()
		review := g.day().AddDate(1, 0, 0)
		name := fmt.Sprintf("%s policy v%d.pdf", t, ver)
		d := file(fmt.Sprintf("pol-%02d", i), Ada, "/Policies/"+owner, name, "pdf")
		d.Date = review.AddDate(-1, 0, 0)
		d.People = []string{reviewer}
		d.Blocks = []F.Block{
			F.Para(owner + ". Version " + strconv.Itoa(ver) + ". Owner: " + reviewer + ". Next review: " + longDate(review) + "."),
			F.Heading("Purpose"), F.Para(g.paragraph(4)),
			F.Heading("Scope"), F.Para(g.paragraph(3)),
			F.Heading("What we expect"), F.Para(g.paragraph(6)), F.Para(g.paragraph(5)),
			F.Heading("Questions"), F.Para("Ask " + reviewer + ", who owns this policy."),
		}
		b.add(d)
		if i%8 == 5 && offered < 3 {
			offered++
			b.offer(Question{Category: "name", Question: "Who owns the " + strings.ToLower(t) + " policy, and when is it next reviewed?", Query: t + " policy",
				Gold: []string{d.ID}, Facts: facts(reviewer, dateFacts(review))})
		}
	}
}

// letters: letters to customers and suppliers, as Word documents.
func (b *build) letters() {
	g := b.g
	offered := 0
	for i := range 45 {
		to := pick(g, customers)
		if i%3 == 0 {
			to = pick(g, suppliers).name
		}
		date := g.day()
		topic := pick(g, []string{"Price review", "Service contract renewal", "Late delivery", "Warranty claim", "Annual visit", "Change of contact"})
		name := fmt.Sprintf("Letter to %s - %s.docx", to, strings.ToLower(topic))
		ref := g.unique(func() string { return fmt.Sprintf("LI/%s/%03d", strings.ToUpper(to[:2]), g.between(100, 999)) })
		d := file(fmt.Sprintf("let-%02d", i), Ada, "/Letters/"+strconv.Itoa(date.Year()), name, "docx")
		d.Date = date
		d.People = []string{"Ada Marsh", to}
		d.Blocks = []F.Block{
			F.Para("Our reference: " + ref + ". " + longDate(date) + "."),
			F.Para("Dear colleagues at " + to + ","),
			F.Para(g.paragraph(4)), F.Para(g.paragraph(3)),
			F.Para("Yours sincerely, Ada Marsh, Operations Manager, Larkfield Instruments"),
		}
		b.add(d)
		if i%20 == 7 && offered < 2 {
			offered++
			b.offer(Question{Category: "name", Question: "What reference number did we put on the letter to " + to + " about " + strings.ToLower(topic) + "?",
				Query: "Letter to " + to, Gold: []string{d.ID}, Facts: facts(ref)})
		}
	}
}

// budgets: department budgets as spreadsheets in the Finance team
// folder.
func (b *build) budgets() {
	g := b.g
	offered := 0
	i := 0
	for _, year := range []int{2025, 2026} {
		for _, dept := range teamsOf {
			for _, half := range []string{"H1", "H2"} {
				rows := [][]string{{"Line", "Budget (GBP)", "Spent (GBP)"}}
				var travel int
				for _, line := range []string{"Staff", "Travel", "Training", "Equipment", "Consumables", "Software", "Contingency"} {
					bud := g.between(2, 400) * 250
					if line == "Travel" {
						travel = bud
					}
					rows = append(rows, []string{line, strconv.Itoa(bud), strconv.Itoa(bud * g.between(40, 120) / 100)})
				}
				format := "ods"
				if i%2 == 0 {
					format = "xlsx"
				}
				name := fmt.Sprintf("Budget %d %s %s.%s", year, half, dept, format)
				d := file(fmt.Sprintf("bud-%02d", i), TeamFinance, "Budgets/"+strconv.Itoa(year), name, format)
				d.Date = time.Date(year, 1, 15, 9, 0, 0, 0, time.UTC)
				d.Sheets = []F.Sheet{{Name: dept + " " + half, Rows: rows}}
				b.add(d)
				if (i%16 == 3 || i%16 == 10) && offered < 2 && year == 2026 {
					offered++
					b.offer(Question{Category: "name", Question: fmt.Sprintf("What is the travel budget in the %s budget for %d %s?", dept, year, half),
						Query: fmt.Sprintf("Budget %d %s %s", year, half, dept), Gold: []string{d.ID}, Facts: facts(strconv.Itoa(travel)),
						Trap: "sixteen budgets of the same layout; the 2025 one of the same team and half is the near-duplicate"})
				}
				i++
			}
		}
	}
}

// clippings: saved web pages (industry news), filler with markup.
func (b *build) clippings() {
	g := b.g
	for i := range 25 {
		p := pick(g, products)
		title := pick(g, []string{"Trade show notes", "Industry roundup", "Standards update", "Market report", "Supplier news"}) + ": " + p.code + " and rivals"
		d := file(fmt.Sprintf("web-%02d", i), Ada, "/Web clippings", fmt.Sprintf("%s %03d.html", strings.SplitN(title, ":", 2)[0], i+1), "html")
		d.Date = g.day()
		d.Blocks = []F.Block{F.Para(g.paragraph(5)), F.Heading("What it means for us"), F.Para(g.paragraph(4))}
		d.Text = F.PlainText(title, d.Blocks)
		b.add(d)
	}
}

// filesNotes: plain-text and Markdown notes kept in Files, and CSV
// exports of stock (SKUs are asked about exactly).
func (b *build) filesNotes() {
	g := b.g
	for i := range 35 {
		ext := pick(g, []string{"txt", "md"})
		name := fmt.Sprintf("%s %d.%s", pick(g, []string{"Ideas", "Checklist", "Packing list", "Call notes", "Reading list", "To remember"}), i+1, ext)
		d := file(fmt.Sprintf("txt-%02d", i), Ada, "/Notes", name, ext)
		d.Date = g.day()
		d.Blocks = []F.Block{F.Para(g.paragraph(3)), F.Para(g.paragraph(2))}
		b.add(d)
	}
	offered := 0
	for i := range 10 {
		date := time.Date(2026, time.Month(i+1), 1, 9, 0, 0, 0, time.UTC)
		rows := [][]string{{"sku", "description", "on_hand", "bin"}}
		var sku, bin string
		var onHand int
		for k := range 40 {
			s := g.unique(func() string { return fmt.Sprintf("SKU%06d", g.between(100000, 999999)) })
			oh, bn := g.between(0, 900), fmt.Sprintf("%c%02d-%d", 'A'+g.n(8), g.between(1, 40), g.between(1, 6))
			if k == 17 {
				sku, onHand, bin = s, oh, bn
			}
			rows = append(rows, []string{s, pick(g, parts), strconv.Itoa(oh), bn})
		}
		d := file(fmt.Sprintf("csv-%02d", i), Ada, "/Exports", fmt.Sprintf("stock export %s.csv", date.Format("2006-01")), "csv")
		d.Date = date
		d.Sheets = []F.Sheet{{Name: "stock", Rows: rows}}
		b.add(d)
		if i%5 == 2 && offered < 2 {
			offered++
			b.offer(Question{Category: "exact", Question: "In the " + date.Format("January 2006") + " stock export, how many of " + sku + " were on hand and in which bin?",
				Query: sku, Gold: []string{d.ID}, Facts: facts(strconv.Itoa(onHand), bin)})
		}
	}
}

// scans: delivery notes and signed forms scanned to PDF or photographed,
// named as scanners and phones name them, so nothing about them is in
// the name and nothing is in a text layer.
func (b *build) scans() {
	g := b.g
	dnCount, formCount, dnOffered, formOffered := 0, 0, 0, 0
	for i := range 150 {
		date := g.day()
		var d *Doc
		if i%5 == 4 {
			d = file(fmt.Sprintf("scan-%03d", i), Ada, "/Camera Uploads", fmt.Sprintf("IMG_%04d.jpg", 2000+i*7), "scan-jpg")
		} else {
			d = file(fmt.Sprintf("scan-%03d", i), Ada, "/Scans/"+strconv.Itoa(date.Year()), "Scan "+date.Format("2006-01-02 150405")+".pdf", "scan-pdf")
		}
		d.Date = date
		s := pick(g, suppliers)
		if i%3 == 2 {
			// A signed form.
			who := g.person()
			ref := g.unique(func() string { return fmt.Sprintf("RA-%04d", g.between(1000, 9999)) })
			d.Blocks = []F.Block{
				F.Heading("Equipment return authorisation " + ref),
				F.Para("Customer: " + pick(g, customers) + ". Instrument: " + pick(g, products).name + ", serial " + fmt.Sprintf("%07d", g.between(1000000, 9999999)) + "."),
				F.Para("Reason for return: " + pick(g, []string{"drifting readings", "cracked housing", "display fault", "failed self-test", "water damage"}) + "."),
				F.Para("Authorised by " + who + " on " + longDate(date) + "."),
			}
			if formCount%12 == 4 && formOffered < 3 {
				formOffered++
				b.offer(Question{Category: "scan", Question: "Who authorised equipment return " + ref + "?", Query: ref, Gold: []string{d.ID}, Facts: facts(who),
					Trap: "only in a scanned form"})
			}
			formCount++
		} else {
			dn := g.unique(func() string { return fmt.Sprintf("DN-%05d", g.between(10000, 99999)) })
			pallets := g.between(1, 24)
			signer := g.person()
			d.Blocks = []F.Block{
				F.Heading(s.name + " delivery note " + dn),
				F.Para("Delivered to: Larkfield Instruments, " + pick(g, sitesOf) + ". Date: " + longDate(date) + "."),
				F.Table([][]string{{"Item", "Pallets"}, {pick(g, parts), strconv.Itoa(pallets)}}),
				F.Para("Received in good condition. Signed: " + signer + "."),
			}
			if dnCount%15 == 3 && dnOffered < 7 {
				dnOffered++
				b.offer(Question{Category: "scan", Question: "How many pallets came on delivery note " + dn + ", and who signed for them?", Query: dn,
					Gold: []string{d.ID}, Facts: facts(strconv.Itoa(pallets), signer), Trap: "only in a scanned page"})
			}
			dnCount++
		}
		b.add(d)
	}
}

// benFiles: Ben's own files (filler; his private probes are needles).
func (b *build) benFiles() {
	g := b.g
	for i := range 30 {
		date := g.day()
		name := fmt.Sprintf("%s %s.docx", pick(g, []string{"Forecast notes", "Board pack draft", "Cash flow thoughts", "Audit prep", "Bank call"}), date.Format("2006-01-02"))
		d := file(fmt.Sprintf("ben-%02d", i), Ben, "/Work", name, "docx")
		d.Date = date
		d.Blocks = []F.Block{F.Para(g.paragraph(4)), F.Para(g.paragraph(3))}
		b.add(d)
	}
}

package corpus

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
)

// The invented world: Larkfield Instruments (a maker of laboratory
// balances, meters and sensors, where Ada Marsh is operations manager and
// Ben Okafor finance director) and the Brookside Family Clinic (a small
// charity clinic whose board Ada serves on as treasurer). Every name here
// is made up; a match with a real person or firm is chance.

// gen is the corpus's random source: one fixed seed, so every build is
// the same. Generators draw from it in a fixed order.
type gen struct {
	r *rand.Rand
	// used keeps numbers and titles unique where a question relies on it.
	used map[string]bool
}

func newGen() *gen {
	return &gen{r: rand.New(rand.NewPCG(20261124, 1)), used: map[string]bool{}}
}

func (g *gen) n(k int) int            { return g.r.IntN(k) }
func (g *gen) between(lo, hi int) int { return lo + g.r.IntN(hi-lo+1) }
func pick[T any](g *gen, xs []T) T    { return xs[g.r.IntN(len(xs))] }

// unique draws from f until it gives a value not drawn before.
func (g *gen) unique(f func() string) string {
	for {
		v := f()
		if !g.used[v] {
			g.used[v] = true
			return v
		}
	}
}

// reserve marks a value as taken (a needle's number the haystack must
// never draw).
func (g *gen) reserve(vs ...string) {
	for _, v := range vs {
		g.used[v] = true
	}
}

// day is a date in 2025 or 2026 (the corpus's two years), at a working
// hour.
func (g *gen) day() time.Time {
	start := time.Date(2025, 1, 6, 0, 0, 0, 0, time.UTC)
	d := start.AddDate(0, 0, g.n(690))
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		d = d.AddDate(0, 0, 1)
	}
	return d.Add(time.Duration(8+g.n(9))*time.Hour + time.Duration(g.n(4)*15)*time.Minute)
}

var firstNames = []string{"Alma", "Bruno", "Cecily", "Dmitri", "Edith", "Farid", "Greta", "Hamish", "Ines", "Jonah", "Kirsten", "Lionel",
	"Maren", "Nikhil", "Odette", "Piers", "Quentin", "Rosalind", "Soren", "Tamsin", "Ulrich", "Verity", "Wendell", "Yasmin", "Zeno",
	"Anouk", "Bertil", "Clemency", "Dorian", "Elspeth", "Fintan", "Gisela", "Horatio", "Imelda", "Jasper", "Leocadia", "Magnus", "Noor"}

var lastNames = []string{"Ashdown", "Brannigan", "Castellane", "Delacroix-Wynn", "Esterhuizen", "Fairweather", "Gallowglass", "Hollister",
	"Ingersoll", "Jarrow", "Kettleborough", "Lindqvist", "Morcambe", "Nethercott", "Oyelaran", "Pemberton-Hay", "Quarrie", "Rothwell",
	"Szymanska", "Thistlewood", "Underhill", "Vasquez-Orme", "Whitlock", "Yardley", "Zabinski", "Abernethy", "Blackwood", "Coulthard"}

// person is an invented full name.
func (g *gen) person() string { return pick(g, firstNames) + " " + pick(g, lastNames) }

type supplier struct{ name, prefix, domain string }

var suppliers = []supplier{
	{"Halvorsen Freight", "HF", "halvorsen-freight.example.org"},
	{"Pinecrest Metals", "PM", "pinecrest-metals.example.org"},
	{"Orbis Glassworks", "OG", "orbis-glass.example.org"},
	{"Tamberlane Electronics", "TE", "tamberlane.example.org"},
	{"Corvid Packaging", "CP", "corvid-packaging.example.org"},
	{"Saltmarsh Chemicals", "SC", "saltmarsh-chem.example.org"},
	{"Feldway Plastics", "FP", "feldway.example.org"},
	{"Northgate Couriers", "NC", "northgate-couriers.example.org"},
	{"Quillon Software", "QS", "quillon.example.org"},
	{"Ravel Cleaning Services", "RC", "ravel-cleaning.example.org"},
	{"Brightwater Labs", "BL", "brightwater-labs.example.org"},
	{"Ostrander Tooling", "OT", "ostrander.example.org"},
}

var customers = []string{"Mercia Water Authority", "St Aldric Hospital", "Kestrel Brewing", "Dunmore Dairy", "Polder Pharmaceuticals",
	"Westfold University", "Harrow Analytical", "Cobalt Bay Aquarium", "Linden Foods", "Gannet Marine Research"}

type product struct{ code, name string }

var products = []product{
	{"LX-200", "LX-200 precision balance"}, {"LX-450", "LX-450 moisture analyser"}, {"TS-9", "TS-9 temperature logger"},
	{"PH-3", "PH-3 bench pH meter"}, {"VS-12", "VS-12 vibration sensor"}, {"CX-7", "CX-7 conductivity probe"},
	{"DM-40", "DM-40 density meter"}, {"HG-5", "HG-5 humidity gauge"}, {"FL-60", "FL-60 flow logger"},
	{"RX-2", "RX-2 refractometer"}, {"BT-8", "BT-8 load cell"}, {"WQ-11", "WQ-11 water quality sonde"},
}

var parts = []string{"stainless weighing pan", "draft shield door", "load cell cable", "calibration weight 200 g", "pH electrode",
	"temperature probe", "USB data cable", "mains adaptor", "level bubble", "foam transit insert", "glass sample cell", "sealing gasket",
	"display module", "keypad membrane", "battery pack", "mounting bracket", "printed manual", "carry case", "sensor housing", "thermal printer"}

var sitesOf = []string{"Harrow site", "Fenwick works", "Dock Road warehouse", "Larkfield head office", "Castleford service centre"}

var teamsOf = []string{"Operations", "Quality", "Sales", "Service", "Procurement", "Health and safety", "Product", "Clinic board"}

var months = []string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}

// money formats an amount in pounds with thousands separators.
func money(pence int) string {
	s := fmt.Sprintf("%d", pence/100)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return fmt.Sprintf("£%s.%02d", b.String(), pence%100)
}

// plainMoney is the same amount without the pound sign, for facts (an
// answer may write "GBP 1,204.50" or "£1204.50": numbers are compared as
// numbers by the scorer).
func plainMoney(pence int) string { return fmt.Sprintf("%d.%02d", pence/100, pence%100) }

// longDate is how documents write a date ("14 March 2026").
func longDate(t time.Time) string { return t.Format("2 January 2006") }

// dateFacts are the forms a date is accepted in.
func dateFacts(t time.Time) string {
	return strings.Join([]string{t.Format("2 January 2006"), t.Format("January 2, 2006"), t.Format("2006-01-02"), t.Format("2 Jan 2006"),
		t.Format("Jan 2, 2006"), t.Format("02/01/2006")}, "|")
}

// Prose: paragraphs that read as ordinary business writing, made from
// sentence patterns and the world's words, for the bulk of documents and
// the long handbooks. They carry no facts a question asks about.

var subjects = []string{"the shift supervisor", "each technician", "the quality lead", "the duty manager", "the receiving clerk",
	"the service engineer", "whoever opens the site", "the person in charge of the area", "the stores team", "the project owner"}

var verbs = []string{"check", "record", "confirm", "review", "inspect", "sign off", "photograph", "label", "file", "report"}

var objects = []string{"the incoming goods", "the calibration certificates", "the cleaning log", "the spare parts shelf",
	"the returns cage", "the test bench", "the temperature records", "the visitor book", "the first-aid kit", "the waste bins",
	"the equipment register", "the open work orders", "the training matrix", "the fire doors", "the delivery notes"}

var whens = []string{"at the start of every shift", "before the end of the working day", "once a week", "on the first Monday of each month",
	"whenever a fault is found", "after any move of equipment", "before a customer visit", "at each handover", "every quarter", "when stock arrives"}

var reasons = []string{"so that problems are found early", "because customers rely on our records", "as the auditors expect to see it",
	"which keeps the site safe", "so nobody has to guess later", "because mistakes here are costly to undo",
	"so the next shift knows where things stand", "which saves time at the year-end check"}

var asides = []string{"Where in doubt, ask before acting.", "Keep notes short and factual.", "Use the shared templates rather than your own.",
	"Nothing here replaces common sense.", "Write the date in full.", "Old versions are kept for two years.",
	"If something cannot be done, say why in the log.", "Photographs help when a fault is hard to describe."}

// sentence is one ordinary sentence.
func (g *gen) sentence() string {
	switch g.n(4) {
	case 0:
		s := pick(g, subjects)
		return strings.ToUpper(s[:1]) + s[1:] + " should " + pick(g, verbs) + " " + pick(g, objects) + " " + pick(g, whens) + ", " + pick(g, reasons) + "."
	case 1:
		w := pick(g, whens)
		return strings.ToUpper(w[:1]) + w[1:] + ", " + pick(g, subjects) + " will " + pick(g, verbs) + " " + pick(g, objects) + "."
	case 2:
		return pick(g, asides)
	default:
		o := pick(g, objects)
		return strings.ToUpper(o[:1]) + o[1:] + " must be kept in order " + pick(g, reasons) + "."
	}
}

// paragraph is n sentences.
func (g *gen) paragraph(n int) string {
	var s []string
	for range n {
		s = append(s, g.sentence())
	}
	return strings.Join(s, " ")
}

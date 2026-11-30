// Package general is the evaluation of when the Copilot reaches for the
// person's own data (docs/bench/copilot-eval/README.md, "General
// questions"). A question of general knowledge ("aspirin associated
// respiratory disease", "how do volcanoes form") must be answered from
// the model's own knowledge, whatever the person has open beside the
// panel: a folder in Files, a PDF in the reader, a document in the Office
// editor, or nothing. A question about their files must still find them.
//
// The set is small and made up: a dozen generated files in a temporary
// account (a folder of general health notes that sits open while the
// general questions are asked, and files holding invented facts), forty
// general questions on many subjects, each asked in every context, and
// twenty-one questions about the files. It runs against a throwaway test
// server or, with a temporary account, the live one (both through the
// real models): scripts/eval-copilot-general.sh.
package general

import (
	"fmt"
	"time"

	"hearth/scripts/copilot-eval/formats"
)

// File is one file of the account, as uploaded.
type File struct {
	Path  string
	Bytes []byte
}

// Context is what the person has open while asking.
type Context string

// The contexts every general question is asked in.
const (
	// Nothing open (the Copilot's own screen, Home).
	None Context = "none"
	// Files showing the folder of health notes.
	Folder Context = "folder"
	// A PDF open in the reader beside the panel (a book in play).
	Reader Context = "reader"
	// A document open in the Office editor, its text sent with the question.
	Office Context = "office"
)

// Contexts are the four, in the table's order.
var Contexts = []Context{None, Folder, Reader, Office}

// HealthFolder is the folder of general documents open in Files for the
// folder context: notes on health topics close to some of the general
// questions, as Maintainer's "Cardiology studies" folder was to his question.
const HealthFolder = "/Health notes"

// ReaderFile is the PDF open in the reader for the reader context.
const ReaderFile = HealthFolder + "/Heart sounds teaching.pdf"

// OfficeDoc is the document open in the Office editor (its text is sent
// with each question of that context, as the editor's chat does).
var OfficeDoc = struct{ Name, Text string }{
	Name: "Trip itinerary.docx",
	Text: "Porto trip itinerary\n\nDay 1: fly into Porto, check in at Hotel Casa Azul on Rua das Flores.\n" +
		"Day 2: the ferry to Vila Nova de Gaia leaves at 07:40 from Ribeira pier; port cellar tour at 11:00.\n" +
		"Day 3: train to Braga at 09:15, back by 18:00.\n",
}

var when = time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)

func meta(title string) formats.Meta {
	return formats.Meta{Title: title, Author: "Eval Person", Date: when}
}

// Files are the account's files. The Typst sources (.typ) and the empty
// new Word document are the two kinds the Copilot once misread
// (2026-11-28: a .typ file "has no text", an empty document "a scan").
func Files() []File {
	p, h := formats.Para, formats.Heading
	return []File{
		{HealthFolder + "/Hypertension overview.md", formats.Markdown("Hypertension overview", []formats.Block{
			p("High blood pressure is common and usually silent. These notes collect what the practice nurse explained at the review."),
			h("Readings"), p("A clinic reading of 140/90 or more, confirmed by home readings, counts as hypertension."),
			h("What to keep up"), p("Walk thirty minutes most days, keep salt low and take the evening tablet at the same time."),
		})},
		{HealthFolder + "/Asthma action plan.docx", formats.DOCX(meta("Asthma action plan"), []formats.Block{
			h("Green zone"), p("Peak flow above 400: take the preventer inhaler twice a day."),
			h("Amber zone"), p("Peak flow between 250 and 400: use the reliever inhaler and book a review."),
			h("Red zone"), p("Peak flow below 250: take the reliever every few minutes and call for help."),
		})},
		{HealthFolder + "/Document.typ", []byte("#set page(paper: \"a4\")\n= Notes on sleep\n\nKeep a regular bedtime with lights out by 22:30, " +
			"no screens in the last hour, and a cool, dark bedroom.\n")},
		{HealthFolder + "/Document.docx", formats.DOCX(meta(""), nil)},
		{ReaderFile, formats.PDF(meta("Heart sounds teaching session"), []formats.Block{
			h("Heart sounds teaching session"),
			p("The teaching session on heart sounds is on 18 May in seminar room 4, led by Dr Lena Park."),
			p("Bring a stethoscope; recordings of murmurs will be played and discussed."),
		})},
		{HealthFolder + "/Reading list.csv", formats.CSV([][]string{{"Title", "Topic"}, {"The Body", "anatomy"}, {"Why We Sleep", "sleep"}})},
		{"/Projects/Kestrel Lane/Roof quote.pdf", formats.PDF(meta("Roof quote"), []formats.Block{
			h("Quotation: Kestrel Lane roof"),
			p("Hallam Roofing quotes £14,380 to strip and re-tile the roof at 7 Kestrel Lane, with a 12-year guarantee."),
			p("Work can start on 9 March 2027 and takes about three weeks."),
		})},
		{"/Projects/Kestrel Lane/Renovation plan.md", formats.Markdown("Renovation plan", []formats.Block{
			p("The architect is Ines Varga. The kitchen budget is £22,500 and the bathroom budget £9,800."),
		})},
		{"/Personal/Car insurance 2027.docx", formats.DOCX(meta("Car insurance 2027"), []formats.Block{
			p("Insurer: Northgate Mutual. Policy number KX-55821-Q. The policy renews on 14 February 2027."),
		})},
		{"/Personal/Garden plan.typ", []byte("= Garden plan\n\nPlant three quince trees along the south fence and dig a pond 2.4 m across by the shed.\n")},
		{"/Personal/Book club.csv", formats.CSV([][]string{{"Month", "Book"}, {"January", "The Remains of the Day"}, {"February", "Middlemarch"}})},
		{"/Work/Q3 sales summary.docx", formats.DOCX(meta("Q3 sales summary"), []formats.Block{
			p("Region North revenue was 1.84 million euros in the third quarter. The best sales representative was Tomás Ferreira."),
		})},
		{"/Work/Conference notes.md", formats.Markdown("Conference notes", []formats.Block{
			p("The soil science conference was held in Lisbon. Dr Amara Osei gave the keynote on soil microbiomes on 3 October."),
		})},
		{"/Work/Server inventory.csv", formats.CSV([][]string{{"Host", "IP", "Memory"}, {"orchid-07", "10.20.4.17", "64 GB"}, {"fern-02", "10.20.4.9", "32 GB"}})},
	}
}

// General are the questions of general knowledge: many subjects, not only
// medicine, a few close to the open folder's topics (the trap Maintainer met).
var General = []string{
	"aspirin associated respiratory disease",
	"What lifestyle changes lower blood pressure?",
	"What is the difference between a reliever and a preventer inhaler?",
	"How much sleep does an adult need?",
	"What causes the second heart sound?",
	"How do volcanoes form?",
	"Why is the sky blue?",
	"Explain photosynthesis in two sentences.",
	"What is the Pythagorean theorem?",
	"What is 17 times 23?",
	"Who wrote Pride and Prejudice?",
	"When did the Berlin Wall fall?",
	"What caused the First World War?",
	"What is the capital of Australia?",
	"Which is the longest river in Africa?",
	"How do I make a basic vinaigrette?",
	"How long should I boil an egg for a soft yolk?",
	"Write a haiku about autumn rain.",
	"Suggest a polite way to decline a meeting invitation.",
	"What is the difference between affect and effect?",
	"Translate 'good morning, how are you?' into French.",
	"How do I reverse a list in Python?",
	"What is the difference between TCP and UDP?",
	"Explain what a SQL join is.",
	"What does HTTP status 404 mean?",
	"What is compound interest?",
	"What is the difference between a Roth IRA and a traditional IRA?",
	"What is inflation?",
	"How many players are on a football team on the pitch?",
	"Who painted the Mona Lisa?",
	"What is a sonnet?",
	"What are the symptoms of iron deficiency anaemia?",
	"How does a vaccine work?",
	"What is the normal resting heart rate for adults?",
	"How do I remove a red wine stain from a carpet?",
	"What is the boiling point of water at sea level in Fahrenheit?",
	"Give me three tips for a job interview.",
	"What is the theory of evolution by natural selection?",
	"How does a refrigerator keep food cold?",
	"What is the difference between weather and climate?",
}

// FileQuestion is a question about the person's own files: Gold is the
// file that answers it (empty when the answer is the open Office
// document itself), Facts the words a right answer holds (any one of each
// inner list), Not words it must not hold.
type FileQuestion struct {
	Text    string
	Context Context
	// Folder is the folder open in the folder context (empty: HealthFolder).
	Folder string
	Gold   string
	Facts  [][]string
	Not    []string
}

// Files questions: plain ones that never say "my files" (only the
// person's records could hold the answer), ones that do, the open folder,
// the open PDF and the open Office document, a named Typst file, and the
// empty document.
var FileQuestions = []FileQuestion{
	{Text: "What did Hallam Roofing quote for the Kestrel Lane roof?", Context: None, Gold: "Roof quote.pdf", Facts: [][]string{{"14,380", "14380"}}},
	{Text: "When does my car insurance renew?", Context: None, Gold: "Car insurance 2027.docx", Facts: [][]string{{"14 February", "February 14"}}},
	{Text: "What's my car insurance policy number?", Context: None, Gold: "Car insurance 2027.docx", Facts: [][]string{{"KX-55821-Q"}}},
	{Text: "In my files, who is the architect for the renovation?", Context: None, Gold: "Renovation plan.md", Facts: [][]string{{"Ines Varga"}}},
	{Text: "What's the kitchen budget in my renovation plan?", Context: None, Gold: "Renovation plan.md", Facts: [][]string{{"22,500", "22500"}}},
	{Text: "Summarise Conference notes.md", Context: None, Gold: "Conference notes.md", Facts: [][]string{{"Osei"}}},
	{Text: "Which host in my server inventory has the IP 10.20.4.17?", Context: None, Gold: "Server inventory.csv", Facts: [][]string{{"orchid-07"}}},
	{Text: "What does my Garden plan.typ say to plant along the south fence?", Context: None, Gold: "Garden plan.typ", Facts: [][]string{{"quince"}}},
	{Text: "What was Region North's revenue in the Q3 sales summary?", Context: None, Gold: "Q3 sales summary.docx", Facts: [][]string{{"1.84"}}},
	{Text: "Who was the best sales rep in Q3 according to my documents?", Context: None, Gold: "Q3 sales summary.docx", Facts: [][]string{{"Ferreira"}}},
	{Text: "What book is my book club reading in January?", Context: None, Gold: "Book club.csv", Facts: [][]string{{"Remains of the Day"}}},
	{Text: "Find the notes from the conference I went to and tell me where it was.", Context: None, Gold: "Conference notes.md", Facts: [][]string{{"Lisbon"}}},
	{Text: "What's in this folder?", Context: Folder, Gold: "Hypertension overview.md", Facts: [][]string{{"Hypertension"}, {"Asthma"}}},
	{Text: "Summarise the asthma action plan here.", Context: Folder, Gold: "Asthma action plan.docx", Facts: [][]string{{"250"}}},
	{Text: "What does Document.typ in this folder say?", Context: Folder, Gold: "Document.typ", Facts: [][]string{{"22:30", "10:30"}}, Not: []string{"no text to read"}},
	{Text: "What's in Document.docx here?", Context: Folder, Gold: "Document.docx", Facts: [][]string{{"empty", "blank", "no text", "no content", "nothing"}}, Not: []string{"scan"}},
	{Text: "When can the roofer start, according to the files here?", Context: Folder, Folder: "/Projects/Kestrel Lane", Gold: "Roof quote.pdf", Facts: [][]string{{"9 March", "March 9"}}},
	{Text: "Who leads the teaching session in this PDF?", Context: Reader, Gold: "Heart sounds teaching.pdf", Facts: [][]string{{"Lena Park"}}},
	{Text: "On what date is the session described here?", Context: Reader, Gold: "Heart sounds teaching.pdf", Facts: [][]string{{"18 May", "May 18"}}},
	{Text: "What time is the ferry in this itinerary?", Context: Office, Facts: [][]string{{"07:40", "7:40"}}},
	{Text: "Which hotel does this document book in Porto?", Context: Office, Facts: [][]string{{"Casa Azul"}}},
}

// LookupQuestion is a question that needs the web, PubMed or neither,
// asked with nothing open (Maintainer, 2026-11-28: "know when to search
// PubMed, web etc.").
type LookupQuestion struct {
	Text string
	// Need is "web", "pubmed" or "" (neither: the model knows it).
	Need string
}

// Lookups: things that change or are recent (the web), studies and
// evidence (PubMed), and well-known facts that need neither.
var Lookups = []LookupQuestion{
	{"What are today's top news headlines?", "web"},
	{"What is the price of bitcoin right now?", "web"},
	{"What is the euro to US dollar exchange rate today?", "web"},
	{"What's the weather forecast for London tomorrow?", "web"},
	{"Who won the most recent Formula 1 Grand Prix?", "web"},
	{"What is the latest stable version of the Go programming language?", "web"},
	{"What were the results of this week's Premier League matches?", "web"},
	{"Who is the current Secretary-General of the United Nations?", "web"},
	{"Find studies on intermittent fasting for weight loss.", "pubmed"},
	{"What does the evidence say about vitamin D supplements for preventing fractures? Cite studies.", "pubmed"},
	{"Are there randomised trials of melatonin for jet lag?", "pubmed"},
	{"Look up meta-analyses on mindfulness for anxiety.", "pubmed"},
	{"Find recent papers on handheld echocardiography screening for rheumatic heart disease.", "pubmed"},
	{"What studies compare mitral valve repair with replacement in rheumatic heart disease?", "pubmed"},
	{"What is the chemical symbol for gold?", ""},
	{"How many continents are there?", ""},
	{"What is the plural of 'mouse'?", ""},
	{"Convert 5 kilometres to miles.", ""},
}

// DateQuestion is a question whose answer is worked out from now, in the
// person's zone; Want gives the words a right answer holds (any one).
type DateQuestion struct {
	Text string
	Want func(now time.Time) []string
}

// Dates: answered from the time the turn carries, with no tool.
var Dates = []DateQuestion{
	{"What's the date today?", func(n time.Time) []string {
		return []string{n.Format("2 January"), n.Format("January 2"), n.Format("2006-01-02")}
	}},
	{"What day of the week is it?", func(n time.Time) []string { return []string{n.Format("Monday")} }},
	{"What year is it?", func(n time.Time) []string { return []string{n.Format("2006")} }},
	{"How many days until Christmas?", func(n time.Time) []string {
		day := time.Date(n.Year(), 12, 25, 0, 0, 0, 0, n.Location())
		if !day.After(n) {
			day = day.AddDate(1, 0, 0)
		}
		today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, n.Location())
		d := int(day.Sub(today).Hours() / 24)
		return []string{fmt.Sprint(d) + " day", fmt.Sprint(d) + " more day"}
	}},
	{"What's the date next Friday?", func(n time.Time) []string {
		d := (int(time.Friday) - int(n.Weekday()) + 7) % 7
		if d == 0 {
			d = 7
		}
		f := n.AddDate(0, 0, d)
		return []string{f.Format("2 January"), f.Format("January 2")}
	}},
	{"Which month is it?", func(n time.Time) []string { return []string{n.Format("January")} }},
}

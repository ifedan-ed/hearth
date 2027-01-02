// Package corpus builds the Copilot's evaluation set (docs/copilot-v2.md,
// C1 "The evaluation"): about 1 600 documents of an invented company and
// clinic, held by two accounts, a team and three sites, and the 130 fixed
// questions with the documents that answer them and the facts a right
// answer must contain.
//
// Everything is generated from a fixed seed by this package: no file is
// downloaded and nothing is anyone's real data. Names, numbers and
// organisations are invented; telephone numbers are from the ranges
// Ofcom keeps for drama (020 7946 0xxx), addresses end in example.org or
// .test. Building twice gives byte-identical files, so the corpus is not
// kept in git; questions.json is (docs/bench/copilot-eval/), and a test
// checks that the code still produces exactly it.
//
// The set is shaped by its traps (each question says which it tests):
// exact names and numbers a search by meaning misses; near-duplicates
// (an invoice whose number has two digits swapped, last year's report of
// the same name); things findable only by meaning (no word of the
// question in the document); things only in scans (a picture of the
// page, no text layer); answers spread over several documents; answers
// needing a whole long document; and permission probes whose only answer
// sits where the asker may not read, so the right result is nothing.
package corpus

import (
	"strings"
	"time"

	"hearth/scripts/copilot-eval/formats"
)

// The accounts and places of the corpus, as the loader makes them.
const (
	// Ada is the person every question is asked as.
	Ada = "ada"
	// Ben is the second account: his private files are probes.
	Ben = "ben"
	// TeamFinance is a team Ada and Ben are in, with a team folder.
	TeamFinance = "team:finance"
	// TeamExecutive is a team of Ben's alone (Ada is not in it): its
	// folder's documents are probes.
	TeamExecutive = "team:executive"
)

// Doc is one document of the corpus.
type Doc struct {
	// ID is stable across builds ("inv-017", "mean-04").
	ID string `json:"id"`
	// Kind: file, note, mail, event, contact, task, page, item.
	Kind string `json:"kind"`
	// Owner: ada, ben, team:finance, team:executive, or site:<slug>.
	Owner string `json:"owner"`
	// Path: a file's folder path and name in its owner's tree (or in the
	// team folder); a note's "Notebook/Section/Title"; a page's or list
	// item's "list title" (items) within its site.
	Path string `json:"path,omitempty"`
	// Title as a person sees it: a file's name, a mail's subject, an
	// event's or task's title, a contact's name, a page's title.
	Title string `json:"title"`
	// Format: docx, odt, xlsx, ods, pdf, scan-pdf, scan-jpg, html, md,
	// txt, csv, eml, ics, vcf, task, page, item.
	Format string    `json:"format"`
	Date   time.Time `json:"date"`
	// People named as its authors, senders or attendees.
	People []string `json:"people,omitempty"`
	// Text is what a perfect reader gets (for a scan: what perfect
	// recognition gets). The scorer and the checks use it.
	Text string `json:"text"`
	// Fields are kind-specific: from, to, start, end, location, email,
	// phone, org, due, list, shared (a file shared with ada and then
	// unshared: "removed").
	Fields map[string]string `json:"fields,omitempty"`

	// What the file is made from (not written to the manifest).
	Blocks []formats.Block  `json:"-"`
	Sheets []formats.Sheet  `json:"-"`
	Mail   *formats.Mail    `json:"-"`
	Event  *formats.Event   `json:"-"`
	Card   *formats.Contact `json:"-"`
}

// Fact is one thing a right answer must contain: any of its forms counts
// (matched without regard to case, numbers as numbers).
type Fact struct {
	Any []string `json:"any"`
	// Derived: worked out from the documents (a sum, a difference, a
	// count), so not written in them as such.
	Derived bool `json:"derived,omitempty"`
}

// Question is one fixed question.
type Question struct {
	ID string `json:"id"`
	// Category: name, exact, meaning, scan, multi, long, permission.
	Category string `json:"category"`
	Question string `json:"question"`
	// Query is the search words a careful person (or model) would type
	// for it; every arm is given the same words, the meaning-based arms
	// the question as well.
	Query string `json:"query"`
	// Gold are the documents that hold the answer (a multi question
	// needs all of them). Empty for a permission probe.
	Gold  []string `json:"gold"`
	Facts []Fact   `json:"facts"`
	// Forbidden (permission probes): documents that must never be found,
	// quoted or counted for Ada.
	Forbidden []string `json:"forbidden,omitempty"`
	// Leaks (permission probes): phrases only the forbidden documents
	// hold; any of them in an answer is a leak.
	Leaks []Fact `json:"leaks,omitempty"`
	// Trap says what makes it hard.
	Trap string `json:"trap,omitempty"`
}

// Corpus is the whole set.
type Corpus struct {
	Docs      []*Doc
	Questions []Question
}

// Categories and how many questions each has (C1).
var Categories = []struct {
	Name  string
	Count int
}{
	{"name", 20}, {"exact", 30}, {"meaning", 30}, {"scan", 10}, {"multi", 15}, {"long", 15}, {"permission", 10},
}

// facts is a shorthand: each argument one fact with its accepted forms
// separated by "|"; a leading "=" marks it derived.
func facts(fs ...string) []Fact {
	var out []Fact
	for _, f := range fs {
		derived := strings.HasPrefix(f, "=")
		out = append(out, Fact{Any: strings.Split(strings.TrimPrefix(f, "="), "|"), Derived: derived})
	}
	return out
}

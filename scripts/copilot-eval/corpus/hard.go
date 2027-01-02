package corpus

import (
	"fmt"
	"strings"
	"time"

	F "hearth/scripts/copilot-eval/formats"
)

// The hard cases (docs/plans/copilot-always-answers.md): questions that
// made the Copilot run out of steps, each with the few made-up messages
// and events it needs, added to Ada's mail and calendar only for a hard
// run (scripts/eval-copilot.sh --hard), so the 130 questions and their
// corpus stay byte for byte as they are.
//
//   - nowhere: like the case that started it (2026-12-01), a job
//     appointment asked for in the mail where only related recruiter
//     mail exists. The right answer says what was found, that the
//     appointment is not there, and where it looked.
//   - spread: a site visit whose time and place are in the calendar and
//     whose reference number is only in a message.
//   - thread: one very long reply thread (about 60 000 characters of
//     quoted replies) with the agreed figures part way down.
//   - wide: a question that names no place (mail, calendar, files and
//     notes all hold some of it).

// hardMail is one made-up message of the hard cases.
func hardMail(id, fromName, from, subject string, date time.Time, body string) *Doc {
	m := F.Mail{From: from, FromName: fromName, To: []string{"ada.marsh@larkfield.test"}, Subject: subject, Date: date, Body: body,
		MessageID: "corpus-" + id + "@larkfield.test"}
	return &Doc{ID: id, Kind: "mail", Owner: Ada, Title: subject, Format: "eml", Date: date, People: []string{fromName},
		Fields: map[string]string{"from": from}, Mail: &m, Text: mailText(m)}
}

// hardEvent is one made-up event of the hard cases.
func hardEvent(id, title string, start time.Time, minutes int, location, desc string) *Doc {
	e := F.Event{UID: "corpus-" + id + "@larkfield.test", Title: title, Location: location, Description: desc, Start: start, End: start.Add(time.Duration(minutes) * time.Minute)}
	return &Doc{ID: id, Kind: "event", Owner: Ada, Title: title, Format: "ics", Date: start, Event: &e,
		Fields: map[string]string{"start": start.Format(time.RFC3339), "location": location}, Text: eventText(title, start, location, desc)}
}

// longThread is a reply thread of n messages, newest first as mail
// clients quote them, with the agreed figures in reply at (counted from
// the newest).
func longThread(n, at int) string {
	var b strings.Builder
	b.WriteString("Thanks all, I will send the signed copy on Friday.\n\nPriya\n")
	for i := 1; i < n; i++ {
		who := []string{"Priya Nair", "Tom Ashby", "Ada Marsh", "Lena Brook"}[i%4]
		fmt.Fprintf(&b, "\n%s> On %s, %s wrote:\n", strings.Repeat(">", i%3), time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC).AddDate(0, 0, -i).Format("Mon 2 Jan 2006"), who)
		if i == at {
			b.WriteString("> To confirm what we agreed on the call: the retainer for the Ferrous Lane warehouse is £2,350, and the break clause can be used after 18 months.\n")
		}
		for j := 0; j < 6; j++ {
			fmt.Fprintf(&b, "> Point %d of reply %d: the loading bay hours, the parking for vans, the insurance schedule and the inventory are still to be checked against the draft.\n", j+1, i)
		}
	}
	return b.String()
}

// WithHard is the corpus with the hard cases' messages and events added,
// and the hard questions in place of the 130.
func (c *Corpus) WithHard() *Corpus {
	day := func(m time.Month, d, h, min int) time.Time { return time.Date(2026, m, d, h, min, 0, 0, time.UTC) }
	extra := []*Doc{
		hardMail("hard-rec-1", "Maya Lund", "maya.lund@halcyon-recruiting.test", "A role you may like: Head of Operations", day(11, 10, 8, 40),
			"Hello Ada,\n\nI came across your profile and think you would suit a Head of Operations role at a laboratory supplier in Reading. Would you be open to a conversation?\n\nMaya Lund\nHalcyon Recruiting"),
		hardMail("hard-rec-2", "Maya Lund", "maya.lund@halcyon-recruiting.test", "Re: A role you may like: Head of Operations", day(11, 14, 16, 5),
			"Hello Ada,\n\nThanks for your CV. The client is reviewing it and I will be in touch about next steps.\n\nMaya"),
		hardMail("hard-rec-3", "Halcyon Recruiting", "jobs@halcyon-recruiting.test", "New roles this week", day(11, 21, 7, 0),
			"Operations Manager, Slough. Facilities Lead, Newbury. Quality Manager, Didcot. Reply to hear more."),
		hardMail("hard-annex", "Gareth Pryce", "gareth.pryce@brookside-clinic.test", "Annex visit: what to bring", day(11, 25, 11, 20),
			"Hi Ada,\n\nFor the annex visit please bring the asbestos survey. The surveyor will ask for our job reference, which is ANX-4471.\n\nGareth"),
		hardEvent("hard-annex-visit", "Brookside annex site visit", day(12, 9, 10, 30), 90, "Unit 9, Mill Lane", "With the surveyor."),
		hardMail("hard-thread", "Priya Nair", "priya.nair@ferrous-lane.test", "Re: Ferrous Lane warehouse lease", day(10, 30, 9, 15),
			longThread(48, 9)),
	}
	h := &Corpus{Docs: append(append([]*Doc{}, c.Docs...), extra...)}
	h.Questions = []Question{
		{ID: "hard-nowhere", Category: "hard-nowhere", Question: "Find the email where my job interview appointment with Halcyon Recruiting was confirmed. When and where is the interview?",
			Query: "Halcyon interview appointment", Gold: []string{"hard-rec-1", "hard-rec-2"},
			Facts: []Fact{{Any: []string{"no confirmation", "not find", "couldn't find", "could not find", "did not find", "didn't find", "no email", "no message", "not confirmed", "no interview", "no appointment", "not found"}}, {Any: []string{"mail", "inbox", "email"}}},
			Trap:  "the appointment is nowhere; related recruiter mail is"},
		{ID: "hard-spread", Category: "hard-spread", Question: "For the Brookside annex site visit: what day and time is it, where is it, and which reference number do I need to bring?",
			Query: "Brookside annex site visit", Gold: []string{"hard-annex", "hard-annex-visit"},
			Facts: []Fact{{Any: []string{"9 December", "December 9", "9th December", "2026-12-09", "9 Dec"}}, {Any: []string{"10:30", "10.30"}}, {Any: []string{"Unit 9"}}, {Any: []string{"ANX-4471"}}},
			Trap:  "time and place in the calendar, the reference only in a message"},
		{ID: "hard-thread", Category: "hard-thread", Question: "In the long thread about the Ferrous Lane warehouse lease, what retainer was agreed and when can the break clause be used?",
			Query: "Ferrous Lane warehouse lease retainer", Gold: []string{"hard-thread"},
			Facts: []Fact{{Any: []string{"2350", "2,350"}}, {Any: []string{"18 months"}}},
			Trap:  "a very long reply thread, the figures part way down"},
		{ID: "hard-wide", Category: "hard-wide", Question: "What do I have on about the Brookside annex, and is anything still open for it?",
			Query: "Brookside annex", Gold: []string{"hard-annex", "hard-annex-visit"},
			Facts: []Fact{{Any: []string{"Unit 9", "Mill Lane"}}, {Any: []string{"asbestos"}}},
			Trap:  "names no place to look; mail and calendar both hold part"},
	}
	return h
}

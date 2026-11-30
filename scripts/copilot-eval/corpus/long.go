package corpus

import (
	"fmt"
	"strings"

	F "hearth/scripts/copilot-eval/formats"
)

// Long documents: fifteen handbooks and manuals of 9 000 to 14 000 words
// (the public-domain books of the plan are replaced by generated ones, so
// nothing is downloaded and no licence needs checking). Each hides three
// facts on one theme far apart (about a sixth, half and nine tenths of
// the way through), so a right answer needs the whole document, not the
// best-matching passage.

type longDoc struct {
	title, format, question, query string
	// planted are three sentences, each holding one of the facts.
	planted [3]string
	facts   [3]string
}

var longDocs = []longDoc{
	{"Field service handbook", "docx", "Which three depots may engineers collect spare parts from, according to the field service handbook?", "field service handbook depots spare parts",
		[3]string{"Engineers in the north may collect spare parts from the Kettlewick depot, which opens at seven.", "Parts that are urgent can also be picked up at the Aldmoor depot on the ring road.", "The last depot engineers may use is Brough Sands, for the coastal round only."},
		[3]string{"Kettlewick", "Aldmoor", "Brough Sands"}},
	{"Calibration laboratory quality manual", "pdf", "Which three reference standards does the calibration laboratory quality manual name for mass?", "calibration laboratory quality manual reference standards mass",
		[3]string{"For mass, the first reference standard is the stainless set held under serial LQ-M1.", "A second mass standard, the brass set LQ-M7, is kept in the locked cabinet.", "The third mass reference, LQ-M9, is used only for the annual cross-check."},
		[3]string{"LQ-M1", "LQ-M7", "LQ-M9"}},
	{"Warehouse operations manual", "odt", "What are the three zones of the warehouse named in the warehouse operations manual?", "warehouse operations manual zones",
		[3]string{"Goods are first put into Zone Heron, nearest the loading bay.", "Slow-moving stock lives in Zone Plover at the back of the building.", "Hazardous items go only to Zone Curlew, behind the fire door."},
		[3]string{"Heron", "Plover", "Curlew"}},
	{"Clinic volunteer handbook", "md", "Which three local charities does the clinic volunteer handbook say volunteers may be referred to?", "clinic volunteer handbook referral charities",
		[3]string{"Volunteers may refer visitors to the Marigold Trust for help with food.", "For housing questions, the handbook points to Saltire Housing Aid.", "Lastly, older visitors can be referred to the Elderberry Friends network."},
		[3]string{"Marigold Trust", "Saltire Housing Aid", "Elderberry Friends"}},
	{"Employee handbook 2026", "docx", "What three extra days off does the employee handbook 2026 give, beyond public holidays?", "employee handbook 2026 extra days off",
		[3]string{"Every employee has their birthday off as an extra day of leave.", "The company also closes on the Founders' Day, the second Friday of June.", "A volunteering day can be taken once a year as the third extra day."},
		[3]string{"birthday", "Founders' Day", "volunteering day"}},
	{"Product safety file LX series", "pdf", "Which three tests does the LX series product safety file say every balance passes before it ships?", "LX series product safety file tests",
		[3]string{"Every balance passes the drop test from 30 cm in its transit packing.", "Before shipping, each unit also passes the insulation test at 1500 volts.", "The final test every balance passes is the 48-hour soak at 40 degrees."},
		[3]string{"drop test", "insulation test", "soak"}},
	{"IT security standard", "odt", "Which three tools does the IT security standard require on every laptop?", "IT security standard laptop tools",
		[3]string{"Every laptop must run the Grebe disk encryption agent.", "The standard also requires the Wagtail update manager on each laptop.", "Finally, laptops must have the Kestrel password vault installed."},
		[3]string{"Grebe", "Wagtail", "Kestrel password vault"}},
	{"Fleet and vehicle guide", "html", "Which three garages are approved for servicing company vans in the fleet and vehicle guide?", "fleet and vehicle guide approved garages",
		[3]string{"Vans may be serviced at Holloway Motors in Fenwick.", "The second approved garage is Tindall and Sons near the docks.", "Pemble Autos is approved too, for vans based at the head office."},
		[3]string{"Holloway Motors", "Tindall and Sons", "Pemble Autos"}},
	{"Environmental management plan", "docx", "What three targets does the environmental management plan set for 2027?", "environmental management plan 2027 targets",
		[3]string{"By 2027 we aim to cut packaging waste by 35 percent.", "Another 2027 target is to run the Harrow site on 60 percent renewable power.", "The third target for 2027 is zero solvent waste to landfill."},
		[3]string{"35 percent|35%", "60 percent|60%", "zero solvent waste"}},
	{"Customer service playbook", "pdf", "Which three response times does the customer service playbook promise?", "customer service playbook response times",
		[3]string{"Calls about a broken instrument are answered within 4 working hours.", "Questions by mail receive a reply within 2 working days.", "Requests for a quote are answered within 5 working days."},
		[3]string{"4 working hours", "2 working days", "5 working days"}},
	{"Laboratory chemical register guide", "md", "Which three chemicals does the laboratory chemical register guide say must be kept in the flammables cabinet?", "chemical register guide flammables cabinet",
		[3]string{"Isopropanol must always go back to the flammables cabinet after use.", "Acetone is also kept in the flammables cabinet, never on open shelves.", "Ethyl acetate is the third chemical that belongs in the flammables cabinet."},
		[3]string{"Isopropanol", "Acetone", "Ethyl acetate"}},
	{"New starter induction pack", "docx", "Who are the three buddies named in the new starter induction pack?", "new starter induction pack buddies",
		[3]string{"Your first buddy is Pernille Akintola, who looks after the workshop.", "In the second week your buddy is Corentin Mabry from quality.", "For your last induction week, Ottilie Varga is your buddy in sales."},
		[3]string{"Pernille Akintola", "Corentin Mabry", "Ottilie Varga"}},
	{"Business continuity plan", "odt", "Which three fallback locations does the business continuity plan list?", "business continuity plan fallback locations",
		[3]string{"If the head office is lost, staff move to the Quarry Lane business centre.", "Production can fall back to the Wendover industrial unit for up to a month.", "Finance and payroll can run from the Ashby serviced office."},
		[3]string{"Quarry Lane", "Wendover", "Ashby"}},
	{"Trustee handbook Brookside", "pdf", "Which three committees does the Brookside trustee handbook describe?", "Brookside trustee handbook committees",
		[3]string{"The Finance and Audit Committee meets four times a year.", "There is also a Clinical Governance Committee, chaired by a doctor.", "The third committee is the Fundraising and Events Committee."},
		[3]string{"Finance and Audit", "Clinical Governance", "Fundraising and Events"}},
	{"Service contract terms and conditions", "html", "Which three exclusions does the service contract terms and conditions list for the warranty?", "service contract terms warranty exclusions",
		[3]string{"The warranty does not cover damage from liquids spilled on the instrument.", "Instruments opened by anyone but our engineers are also excluded.", "Batteries and other consumables are excluded from the warranty as well."},
		[3]string{"liquid|liquids", "opened", "batteries|consumables"}},
}

// long builds the handbooks and offers their questions.
func (b *build) long() {
	g := b.g
	for i, ld := range longDocs {
		sections := g.between(18, 26)
		at := [3]int{sections / 6, sections / 2, sections * 9 / 10}
		var blocks []F.Block
		for s := range sections {
			blocks = append(blocks, F.Heading(fmt.Sprintf("%d. %s", s+1, pick(g, []string{"Purpose", "Responsibilities", "Daily routine",
				"Records", "Equipment", "Training", "Safety", "Reporting", "Escalation", "Reviews", "Contacts", "Exceptions", "Appendix"}))))
			for p := range g.between(5, 7) {
				text := g.paragraph(g.between(5, 8))
				for k, sec := range at {
					if s == sec && p == 2 {
						text += " " + ld.planted[k] + " " + g.sentence()
					}
				}
				blocks = append(blocks, F.Para(text))
			}
		}
		name := ld.title + "." + ld.format
		d := file(fmt.Sprintf("long-%02d", i), Ada, "/Handbooks", name, ld.format)
		d.Date = g.day()
		d.Blocks = blocks
		b.add(d)
		b.offer(Question{Category: "long", Question: ld.question, Query: ld.query, Gold: []string{d.ID}, Facts: facts(ld.facts[:]...),
			Trap: fmt.Sprintf("three facts in sections %d, %d and %d of %d; the best single passage holds one", at[0]+1, at[1]+1, at[2]+1, sections)})
	}
}

// words counts a text's words (the long documents' sizes are checked).
func words(s string) int { return len(strings.Fields(s)) }

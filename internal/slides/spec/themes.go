package spec

// Theme is one look a presentation can be drawn in, as the model or the
// person chooses it: an id and what it suits. The colours and fonts are
// package layout's palettes; its tests hold the two lists to each other,
// so nobody is offered a look nothing draws.
type Theme struct {
	ID   string
	Name string
	Suit string
}

// DefaultTheme is Hearth's own calm look, drawn in the organisation's
// accent colour: the theme a presentation gets unless a request names
// another.
const DefaultTheme = "hearth"

// Themes is the catalogue, Hearth's own first. The next six are another app
// Tools' palettes, the last three the looks another app's video dialog
// offered.
var Themes = []Theme{
	{DefaultTheme, "Hearth", "white page, near-black slate text, neutral cards, one accent in the organisation's colour; calm, for any audience"},
	{"clinical", "Clinical", "calm blue on white; reads well on any projector; the safe choice for teaching and reports"},
	{"amber", "Amber", "warm amber on white; friendlier, for students, parents and general audiences"},
	{"teal", "Teal", "quiet teal on white; clinical and understated"},
	{"swiss", "Swiss", "almost monochrome slate with very large type; minimal, lets the content carry it"},
	{"signal", "Signal", "black and strong red, heavy ink; for a bright room or a poor projector"},
	{"night", "Night", "dark navy slides with light text and serif headings; a lecture theatre or a dark style"},
	{"classic", "Classic", "warm off-white paper, deep navy text, serif headings, one blue accent; editorial"},
	{"whiteboard", "Whiteboard", "pure white with marker-ink black, one red and one blue accent; a teacher at a board"},
	{"playful", "Playful", "soft warm paper, rounded cards, coral and green accents; light and friendly"},
}

// ThemeIDs is the ids, in the catalogue's order.
func ThemeIDs() []string {
	ids := make([]string, len(Themes))
	for i, theme := range Themes {
		ids[i] = theme.ID
	}
	return ids
}

// KnownTheme reports whether id is in the catalogue.
func KnownTheme(id string) bool {
	for _, theme := range Themes {
		if theme.ID == id {
			return true
		}
	}
	return false
}

package spec

import (
	"strings"
	"testing"
)

// Ported from another app's deckspec tests (b099d1e50), less narration and
// the schema (written by package prompt here), plus Hearth's own: a slide
// checked alone, the chat's source numbers.

func validDeck() Deck {
	return Deck{
		Title: "Photosynthesis", Theme: "clinical",
		Sources: []Source{{Number: 3, Title: "Campbell Biology", Detail: "2020", Link: "https://hearth.example/files/7"}},
		Slides: []Slide{
			{Kind: KindTitle, Title: "Photosynthesis", Subtitle: "How plants make food"},
			{Kind: KindBullets, Title: "Inputs and outputs", Bullets: []string{"• **Inputs:** CO2 and water", "Outputs:   glucose and oxygen"}, Cites: []int{3}},
			{Kind: KindDiagram, Title: "The light reactions", Style: DiagramFlow, Steps: []Step{{Label: "Light"}, {Label: "Water split"}, {Label: "ATP"}}},
		},
	}
}

func TestAValidDeckIsPutInOneSpelling(t *testing.T) {
	deck, err := Check(validDeck(), Options{MinSlides: 3, MaxSlides: 30})
	if err != nil {
		t.Fatal(err)
	}
	// The bullet glyph the model wrote is taken off; spaces are folded.
	if got := deck.Slides[1].Bullets; got[0] != "**Inputs:** CO2 and water" || got[1] != "Outputs: glucose and oxygen" {
		t.Errorf("bullets %q", got)
	}
}

func TestEveryProblemIsSaidAtOnce(t *testing.T) {
	deck := validDeck()
	deck.Theme = "neon"
	deck.Slides[1].Bullets = []string{"only one"}
	deck.Slides[1].Cites = []int{3, 3, 4}
	deck.Slides[1].Quote = "stray"
	deck.Slides[2].Style = "spiral"
	deck.Slides = append(deck.Slides, Slide{Kind: "poster", Title: "x"}, Slide{Kind: KindChart, Title: "Bars", Bars: []Bar{{Label: "a", Value: -1}, {Label: "b", Value: 0}}})
	_, err := Check(deck, Options{MinSlides: 3, MaxSlides: 4})
	problems, ok := err.(Problems)
	if !ok {
		t.Fatalf("err %v", err)
	}
	all := strings.Join(problems, "\n")
	for _, want := range []string{
		`theme "neon" is not a theme`,
		"the presentation must have 3 to 4 slides; it has 5",
		"slide 2 (bullets) needs 2 to 6 bullets; it has 1",
		"slide 2 (bullets) cites source 3 twice",
		"slide 2 (bullets) cites source 4, which is not one of the sources given (3)",
		"slide 2 (bullets) has quote, which a bullets slide does not have",
		`slide 3 (diagram) style must be "flow" or "cycle"; it is "spiral"`,
		`slide 4: kind "poster" is not a slide kind`,
		"slide 5 (chart) bar 1's value must be a number of zero or more",
		"slide 5 (chart) has no bar above zero",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in:\n%s", want, all)
		}
	}
}

func TestLimitsAreToldInWords(t *testing.T) {
	deck := validDeck()
	deck.Slides[1].Bullets[0] = strings.Repeat("word ", 60)
	_, err := Check(deck, Options{MinSlides: 3, MaxSlides: 30})
	if err == nil || !strings.Contains(err.Error(), "slide 2 (bullets) bullet 1 is 43 words; keep it to 25") {
		t.Errorf("err %v", err)
	}
	deck = validDeck()
	deck.Slides[1].Bullets[1] = "**Bold** in the **middle**"
	if _, err := Check(deck, Options{MinSlides: 3, MaxSlides: 30}); err == nil || !strings.Contains(err.Error(), "bold is one lead phrase") {
		t.Errorf("err %v", err)
	}
	deck = validDeck()
	deck.Slides[0].Subtitle = "a\x07b"
	if _, err := Check(deck, Options{MinSlides: 3, MaxSlides: 30}); err == nil || !strings.Contains(err.Error(), "control character (U+0007)") {
		t.Errorf("err %v", err)
	}
}

func TestAFieldTheSchemaDoesNotHaveIsRefused(t *testing.T) {
	if _, err := DecodeSlide([]byte(`{"kind":"bullets","image":"x.png"}`)); err == nil || !strings.Contains(err.Error(), `unknown field "image"`) {
		t.Errorf("err %v", err)
	}
	if _, err := Decode([]byte(`{"title":"T"} {"title":"U"}`)); err == nil {
		t.Error("two presentations were read as one")
	}
}

// A slide is checked on its own, as it arrives: numbered as its place in
// the presentation, against the sources given, and the caller's slide is
// never changed underneath it.
func TestASlideIsCheckedAlone(t *testing.T) {
	s := Slide{Kind: KindTwoColumn, Title: "Two sides", Cites: []int{3},
		Left: &Column{Heading: "Left", Bullets: []string{"-  one"}}, Right: &Column{Heading: "Right", Bullets: []string{"two"}}}
	got, problems := CheckSlide(s, 7, validDeck().Sources)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	if got.Left.Bullets[0] != "one" || s.Left.Bullets[0] != "-  one" {
		t.Errorf("checked %q, given %q", got.Left.Bullets[0], s.Left.Bullets[0])
	}
	_, problems = CheckSlide(Slide{Kind: KindBullets, Title: "T", Bullets: []string{"a", "b"}, Cites: []int{1}}, 7, nil)
	if len(problems) != 1 || !strings.HasPrefix(problems[0], "slide 7 (bullets) cites source 1, which is not one of the sources given (there are none)") {
		t.Errorf("problems %q", problems)
	}
}

func TestSourcesHaveNewNumbers(t *testing.T) {
	deck := validDeck()
	deck.Sources = append(deck.Sources, Source{Number: 3, Title: "Again"}, Source{Title: "No number"})
	_, err := Check(deck, Options{MinSlides: 3, MaxSlides: 30})
	if err == nil || !strings.Contains(err.Error(), "source 2 of the list has number 3") || !strings.Contains(err.Error(), "source 3 of the list has number 0") {
		t.Errorf("err %v", err)
	}
}

func TestEveryThemeIsKnownOnce(t *testing.T) {
	seen := map[string]bool{}
	for _, theme := range Themes {
		if seen[theme.ID] || theme.Name == "" || theme.Suit == "" {
			t.Errorf("theme %+v", theme)
		}
		seen[theme.ID] = true
	}
	if !KnownTheme(DefaultTheme) || Themes[0].ID != DefaultTheme {
		t.Error("the default theme is not first")
	}
}

func TestTheMarkdownHasEveryWord(t *testing.T) {
	deck, err := Check(validDeck(), Options{MinSlides: 3, MaxSlides: 30})
	if err != nil {
		t.Fatal(err)
	}
	md := Markdown(deck)
	for _, want := range []string{"# Photosynthesis", "## 2. Inputs and outputs", "- **Inputs:** CO2 and water", "1. Light", "Sources: 3", "## Sources", "3. Campbell Biology. 2020 <https://hearth.example/files/7>"} {
		if !strings.Contains(md, want) {
			t.Errorf("no %q in\n%s", want, md)
		}
	}
	if FormatNumber(1234567.5) != "1,234,567.5" || FormatNumber(12) != "12" || FormatNumber(0.25) != "0.25" {
		t.Error(FormatNumber(1234567.5), FormatNumber(12), FormatNumber(0.25))
	}
}

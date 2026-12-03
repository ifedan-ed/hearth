package spec

import (
	"fmt"
	"strings"
)

// Guide is what a model is told about the slide kinds: each kind's fields
// with their counts and limits in words, and what makes a slide good. It
// is the same bytes every time (the limits are constants), so a prompt
// that starts with it is cached by the provider.
//
// Limits are told in words (charsPerWord characters a word): a model
// cannot count characters, and a limit it can keep is one that is not
// refused.
//
// Origin: another app's deckspec Instructions (b099d1e50), less themes,
// narration and the source list, which Hearth does not ask the model for.
func Guide() string {
	var b strings.Builder
	fmt.Fprintf(&b, `Slide kinds and their fields (every slide has kind and title, except that a quote's title is optional):
- title: the opening slide. subtitle optional (up to %d words). Only the first slide.
- section: a divider before a new part of a longer presentation. subtitle optional.
- bullets: 2 to 6 bullets of up to %d words each; a bullet may lead with a short **bold** phrase, like "**Light reactions:** make ATP and NADPH".
- two_column: left and right, each a heading (up to %d words) and 1 to 5 bullets of up to %d words.
- comparison: columns, 2 or 3 names; rows, 2 to 5, each an aspect (up to %d words) and one cell per column (up to %d words).
- quote: quote (up to %d words, no quotation marks), attribution.
- timeline: events, 3 to 6 in order, each a label (when: up to %d words) and text (up to %d words).
- stats: stats, 2 to 4, each a value as it should read ("72%%", "1.2 million", "3x"; up to %d characters) and a label (up to %d words). Only figures the material states.
- diagram: style "flow" (stages in order) or "cycle" (the last leads back to the first); steps, 3 to 6, each a label (up to %d words) and optional text (up to %d words).
- chart: a bar chart. bars, 2 to 8, each a label (up to %d words) and a number from the material; unit; caption saying what is measured and where it comes from. Never invent or estimate a number.
- picture: a picture Hearth puts in, with a caption (up to %d words) under it, or beside 1 to 4 bullets (up to %d words each); alt says what the picture shows (up to %d words). Only for a slide the outline gave a picture.
- figure: a figure Hearth draws from figure, an object {"type", "alt", "spec"} of the figure type the outline chose (its fields are given when the slide is asked for); caption optional (up to %d words). For a line chart, a pie, a scatter plot, a flowchart, a concept map and the like; bars are a chart and stages a diagram.

Every slide may also have notes (speaker notes, up to %d words: what to say over the slide) and cites (the numbers of the material's sources it draws on).

What makes a good slide:
- One idea per slide, with a title that states it ("Insulin lowers blood glucose", not "Insulin").
- The kind that shows the shape of the idea: a sequence is a diagram or a timeline, two options are a comparison, a few striking numbers are stats, measured quantities are a chart. Bullets are for what has no better shape.
- Short, concrete text: phrases, not paragraphs. Detail goes in the notes.
- Plain text everywhere: no Markdown except the one bold lead phrase of a bullet, no HTML, no emoji, no bullet characters.
- Only facts the material supports.
`, words(maxSubtitle), words(maxBullet), words(maxColumnHead), words(maxColumnBullet), words(maxAspect), words(maxCell),
		words(maxQuote), words(maxEventLabel), words(maxEventText), maxStatValue, words(maxStatLabel), words(maxStepLabel), words(maxStepText),
		words(maxBarLabel), words(maxCaption), words(maxBullet), words(maxAlt), words(maxCaption), words(maxNotes))
	return b.String()
}

// KindNames is every kind's name, for a schema's enum.
func KindNames() []string {
	names := make([]string, len(Kinds))
	for i, k := range Kinds {
		names[i] = string(k)
	}
	return names
}

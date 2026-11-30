package llmtest

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// PresentationSystem is how the presentation prompts begin
// (internal/slides/prompt's common rules, held equal by its tests): a
// request whose system message starts so is a presentation's outline or
// slide call, answered by Presentation.
const PresentationSystem = "You write presentations for Hearth"

// Presentation answers a presentation's model calls as plain rules, so a
// test knows what will happen:
//
//   - the outline: a title line, then the slides asked for ("about N
//     slides" or "exactly N slides"; one fewer when the subject says
//     "short outline", and the missing lines when asked for them, unless
//     it says "stays short"), the first a title slide, the others in turn bullets,
//     stats, diagram, timeline, comparison, two_column, quote and chart;
//   - a slide: a valid slide of its kind, citing source 1 when the
//     material has one;
//   - a subject saying "too long": slide 2's first answer is far too
//     long (sent back once, then right); "always too long": every answer
//     for slide 2 is too long (cut to fit in the end); "fails": slide 3's
//     calls fail (made plain from its outline line); "no outline": the
//     outline call fails;
//   - "slowly" in the subject: slide n takes n times SlowSlide, so a
//     browser test can see a presentation being built and reload in the
//     middle;
//   - "pictures" in the subject: slide 2 shows the person's picture 1
//     with a caption when the outline offers it, slide 3 a picture to be
//     made, beside bullets, when the outline may have one made, and
//     slide 4 is a line chart figure (slide 4's figure is wrong the first
//     time when the subject says "bad figure").
func Presentation(r Request) Reply {
	system := r.Messages[0].Text()
	// The task is the first user message; a slide sent back adds the
	// stand-in's answer and the problems after it.
	task := ""
	if len(r.Messages) > 1 {
		task = r.Messages[1].Text()
	}
	subject := strings.ToLower(task)
	cites := strings.Contains(system, "\n[1] ")
	if strings.Contains(task, "Write the presentation's outline") {
		if strings.Contains(subject, "no outline") {
			return Reply{Status: 500, ErrorMessage: "the stand-in will not outline"}
		}
		// The subject line alone: the rest of the request names pictures
		// whatever the subject.
		first, _, _ := strings.Cut(subject, "\n")
		text := outline(task, first, cites)
		if strings.Contains(first, "short outline") {
			// The last line left out, as a model counting the title apart
			// did.
			lines := strings.Split(strings.TrimSpace(text), "\n")
			text = strings.Join(lines[:len(lines)-1], "\n") + "\n"
		}
		return Reply{Text: text}
	}
	if m := missingAsked.FindStringSubmatch(task); m != nil {
		if strings.Contains(subject, "stays short") {
			return Reply{Text: ""}
		}
		from, _ := strconv.Atoi(m[2])
		to, _ := strconv.Atoi(m[3])
		var lines []string
		for i := from; i <= to; i++ {
			lines = append(lines, mustJSON(map[string]any{"kind": "bullets", "title": fmt.Sprintf("Slide %d of the stand-in", i), "says": fmt.Sprintf("What slide %d says.", i)}))
		}
		return Reply{Text: strings.Join(lines, "\n") + "\n"}
	}
	if m := rewriteAsked.FindStringSubmatch(task); m != nil {
		// A slide written again or added from the chat: the kind its
		// request names (a timeline, stats), else bullets; a slide that
		// keeps its kind keeps it.
		n, _ := strconv.Atoi(m[1] + m[2])
		kind := "bullets"
		if k := keptKind.FindStringSubmatch(task); k != nil {
			kind = k[1]
		}
		for _, k := range []string{"timeline", "stats", "quote"} {
			if strings.Contains(strings.ToLower(m[3]), k) {
				kind = k
			}
		}
		return Reply{Text: slideJSON(kind, n, cites, 3)}
	}
	m := slideAsked.FindStringSubmatch(task)
	if m == nil {
		return Reply{Text: "{}"}
	}
	n, _ := strconv.Atoi(m[1])
	kind := m[2]
	first := len(r.Messages) <= 2
	if strings.Contains(subject, "slowly") {
		// Each slide later than the one before, so the slides arrive one
		// by one even side by side.
		sleepFor(n)
	}
	switch {
	case n == 3 && strings.Contains(subject, "fails"):
		return Reply{Status: 500, ErrorMessage: "the stand-in failed this slide"}
	case n == 2 && (strings.Contains(subject, "always too long") || first && strings.Contains(subject, "too long")):
		return Reply{Text: slideJSON(kind, n, cites, 60)}
	case kind == "figure" && first && strings.Contains(subject, "bad figure"):
		return Reply{Text: `{"kind":"figure","title":"Slide 4 of the stand-in","figure":{"type":"line_chart","alt":"x","spec":{}}}`}
	}
	return Reply{Text: slideJSON(kind, n, cites, 3)}
}

// SlowSlide is how long each slide waits, times its number, when the
// subject says "slowly".
var SlowSlide = 1500 * time.Millisecond

var slideAsked = regexp.MustCompile(`Write slide (\d+) \(([a-z_]+)\)`)

// rewriteAsked is prompt.Rewrite's request: slide n again, or a new one,
// with the person's words.
var rewriteAsked = regexp.MustCompile(`(?:Slide (\d+) is now:[\s\S]*The person asks to change it: |The person asks for a new slide (\d+): )(.*)`)
var keptKind = regexp.MustCompile(`Its kind stays ([a-z_]+)\.`)
var aboutN = regexp.MustCompile(`(?:about|exactly) (\d+) slides`)

// missingAsked is prompt.More's request.
var missingAsked = regexp.MustCompile(`Write the outline's missing (\d+) lines, for slides (\d+) to (\d+)`)

// standinKinds are the kinds the stand-in's outline goes through.
var standinKinds = []string{"bullets", "stats", "diagram", "timeline", "comparison", "two_column", "quote", "chart", "section"}

func outline(task, lower string, cites bool) string {
	n := 6
	if m := aboutN.FindStringSubmatch(task); m != nil {
		n, _ = strconv.Atoi(m[1])
	}
	subject := strings.TrimSpace(strings.SplitN(strings.TrimPrefix(task, "The person asked for a presentation on:"), "\n", 2)[0])
	var lines []string
	for i := 1; i <= n; i++ {
		kind := "title"
		if i > 1 {
			kind = standinKinds[(i-2)%len(standinKinds)]
		}
		line := map[string]any{"kind": kind, "title": fmt.Sprintf("Slide %d of the stand-in", i), "says": fmt.Sprintf("What slide %d says.", i)}
		if i == 1 {
			// The title slide's line names the presentation.
			line["title"], line["says"] = "Stand-in: "+subject, "A presentation made by rules"
		}
		if cites && i > 1 {
			line["cites"] = []int{1}
		}
		if strings.Contains(lower, "pictures") {
			switch {
			case i == 2 && strings.Contains(task, "\n- 1: "):
				line["kind"], line["picture"] = "picture", map[string]any{"file": 1}
			case i == 3 && strings.Contains(task, `"picture": {"prompt"`):
				line["kind"], line["picture"] = "picture", map[string]any{"prompt": "A green leaf in sunlight, photograph"}
			case i == 4 && strings.Contains(task, "line_chart"):
				line["kind"], line["figure"] = "figure", "line_chart"
			}
		}
		lines = append(lines, mustJSON(line))
	}
	return strings.Join(lines, "\n") + "\n"
}

// standinWords are the stand-in's slides' words.
var standinWords = strings.Fields(`leaves light water sugar oxygen carbon roots stems xylem phloem stomata chlorophyll
	petals pollen nectar seeds fruit bark buds thorns moss ferns algae fungi spores sap resin vines shoots tubers
	bulbs cones needles lichen mulch humus clay loam sand gravel`)

// slideJSON is a slide of kind; words is how long each text is.
func slideJSON(kind string, n int, cites bool, words int) string {
	// Each slide's words come from its own stretch of the vocabulary, so
	// the stand-in's slides never repeat each other's points
	// (compose.Repeats); slide n and n+10 share one.
	w := func(i int) string {
		out := make([]string, words)
		for j := range out {
			out[j] = standinWords[(n*4+i+j)%len(standinWords)]
		}
		return strings.Join(out, " ")
	}
	s := map[string]any{"kind": kind, "title": fmt.Sprintf("Slide %d of the stand-in", n), "notes": "What to say over slide " + strconv.Itoa(n) + "."}
	switch kind {
	case "title":
		s["subtitle"] = "A presentation made by rules"
	case "section":
		s["subtitle"] = w(1)
	case "bullets":
		s["bullets"] = []string{"**Light:** " + w(1), w(2), w(3)}
	case "stats":
		s["stats"] = []map[string]string{{"value": "72%", "label": w(1)}, {"value": "3x", "label": w(2)}}
	case "diagram":
		s["style"] = "flow"
		s["steps"] = []map[string]string{{"label": "Light", "text": w(1)}, {"label": "Water", "text": w(2)}, {"label": "Sugar", "text": w(3)}}
	case "timeline":
		s["events"] = []map[string]string{{"label": "1771", "text": w(1)}, {"label": "1779", "text": w(2)}, {"label": "1804", "text": w(3)}}
	case "comparison":
		s["columns"] = []string{"Light", "Dark"}
		s["rows"] = []map[string]any{{"aspect": "Where", "cells": []string{w(1), w(2)}}, {"aspect": "Makes", "cells": []string{w(3), w(4)}}}
	case "two_column":
		s["left"] = map[string]any{"heading": "Inputs", "bullets": []string{w(1), w(2)}}
		s["right"] = map[string]any{"heading": "Outputs", "bullets": []string{w(3)}}
	case "quote":
		delete(s, "title")
		s["quote"] = w(5)
		s["attribution"] = "A botanist"
	case "picture":
		s["alt"] = "A " + w(1)
		if n == 3 {
			s["bullets"] = []string{w(1), w(2)}
		} else {
			s["caption"] = "The " + w(2)
		}
	case "figure":
		s["figure"] = map[string]any{"type": "line_chart", "alt": "Sugar made rises with light.",
			"spec": map[string]any{"x_axis": map[string]any{"label": "Light", "unit": "hours"},
				"series": []map[string]any{{"label": "Sugar", "points": [][]float64{{0, 0}, {2, 3}, {4, 7}, {6, 9}}}}}}
		s["caption"] = "Made-up figures"
	case "chart":
		s["bars"] = []map[string]any{{"label": "Oak", "value": 12}, {"label": "Maize", "value": 30}}
		s["unit"] = "%"
		s["caption"] = "Made-up figures"
	}
	if cites && kind != "title" {
		s["cites"] = []int{1}
	}
	return mustJSON(s)
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

package llmtest

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// InfographicSystem is how the infographic prompts begin
// (internal/slides/postercompose).
const InfographicSystem = "You write infographics for Hearth"

// Infographic answers an infographic's model calls as plain rules: the
// outline is a head line (two key numbers, a takeaway) and the sections
// asked for ("about N sections" or "exactly N sections"); a section is
// its heading and three short points; "slowly" in the subject makes
// section n take n times SlowSlide.
func Infographic(r Request) Reply {
	task := ""
	if len(r.Messages) > 1 {
		task = r.Messages[1].Text()
	}
	subject, _, _ := strings.Cut(strings.ToLower(task), "\n")
	if strings.Contains(task, "Write the infographic's outline") {
		n := 4
		if m := sectionsAsked.FindStringSubmatch(task); m != nil {
			n, _ = strconv.Atoi(m[1])
		}
		title := strings.TrimSpace(strings.TrimPrefix(strings.SplitN(task, "\n", 2)[0], "The person asked for an infographic on:"))
		lines := []string{mustJSON(map[string]any{"title": "Stand-in: " + title, "subtitle": "An infographic made by rules",
			"key_numbers": []map[string]string{{"value": "72%", "label": "of the stand-in's words are made up"}, {"value": "3x", "label": "faster than one call"}},
			"takeaway":    "A poster made section by section."})}
		for i := 1; i <= n; i++ {
			lines = append(lines, mustJSON(map[string]any{"heading": fmt.Sprintf("Panel %d", i), "says": fmt.Sprintf("What panel %d covers", i)}))
		}
		return Reply{Text: strings.Join(lines, "\n") + "\n"}
	}
	m := panelAsked.FindStringSubmatch(task)
	if m == nil {
		return Reply{Text: "{}"}
	}
	n, _ := strconv.Atoi(m[1])
	if strings.Contains(subject, "slowly") {
		sleepFor(n)
	}
	var points []string
	for i := range 3 {
		points = append(points, "The "+standinWords[(n*5+i)%len(standinWords)]+" and the "+standinWords[(n*5+i+1)%len(standinWords)])
	}
	return Reply{Text: mustJSON(map[string]any{"heading": fmt.Sprintf("Panel %d", n), "points": points})}
}

var panelAsked = regexp.MustCompile(`Write section (\d+)\. Answer with one JSON object`)

package llmtest

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ReportSystem is how the report prompts begin (internal/reports/prompt).
const ReportSystem = "You write reports for Hearth"

// Report answers a report's model calls as plain rules:
//
//   - the outline: a title line, then the sections asked for ("about N
//     sections" or "exactly N sections"; one fewer when the subject says
//     "short outline"); section 2 has a line chart figure when figures
//     are offered, section 3 a made picture when pictures may be made;
//   - the missing lines when asked for them;
//   - a section: a heading, a paragraph citing source 1 when the material
//     has one, a list, and a table from section 2 on; a figure block when
//     its request names one, a picture block when it has one;
//   - "too wide" in the subject: section 2's first answer has a table
//     wider than the page (sent back once); "fails": section 3's calls
//     fail (made plain from its line); "slowly": section n takes n times
//     SlowSlide.
func Report(r Request) Reply {
	system := r.Messages[0].Text()
	task := ""
	if len(r.Messages) > 1 {
		task = r.Messages[1].Text()
	}
	lower := strings.ToLower(task)
	subject, _, _ := strings.Cut(lower, "\n")
	cites := strings.Contains(system, "\n[1] ")
	switch {
	case strings.Contains(task, "Write the report's outline"):
		n := 4
		if m := sectionsAsked.FindStringSubmatch(task); m != nil {
			n, _ = strconv.Atoi(m[1])
		}
		if strings.Contains(subject, "short outline") {
			n--
		}
		title := strings.TrimSpace(strings.TrimPrefix(strings.SplitN(task, "\n", 2)[0], "The person asked for a report on:"))
		lines := []string{mustJSON(map[string]any{"title": "Stand-in: " + title, "subtitle": "A report made by rules"})}
		for i := 1; i <= n; i++ {
			l := map[string]any{"heading": fmt.Sprintf("Section %d of the stand-in", i), "says": fmt.Sprintf("What section %d covers", i)}
			if cites {
				l["cites"] = []int{1}
			}
			if i == 2 && strings.Contains(task, "line_chart") {
				l["figure"] = "line_chart"
			}
			if i == 3 && strings.Contains(task, `"picture": {"prompt"`) {
				l["picture"] = map[string]any{"prompt": "A beehive in a meadow, photograph"}
			}
			lines = append(lines, mustJSON(l))
		}
		return Reply{Text: strings.Join(lines, "\n") + "\n"}
	case missingSections.MatchString(task):
		m := missingSections.FindStringSubmatch(task)
		from, _ := strconv.Atoi(m[2])
		to, _ := strconv.Atoi(m[3])
		var lines []string
		for i := from; i <= to; i++ {
			lines = append(lines, mustJSON(map[string]any{"heading": fmt.Sprintf("Section %d of the stand-in", i), "says": fmt.Sprintf("What section %d covers", i)}))
		}
		return Reply{Text: strings.Join(lines, "\n") + "\n"}
	}
	m := sectionAsked.FindStringSubmatch(task)
	if m == nil {
		return Reply{Text: "{}"}
	}
	n, _ := strconv.Atoi(m[1])
	if strings.Contains(subject, "slowly") {
		sleepFor(n)
	}
	if n == 3 && strings.Contains(subject, "fails") {
		return Reply{Status: 500, ErrorMessage: "the stand-in failed this section"}
	}
	cite := ""
	if cites {
		cite = " [1]"
	}
	w := func(i int) string {
		return strings.Join([]string{standinWords[(n*7+i)%len(standinWords)], standinWords[(n*7+i+1)%len(standinWords)], standinWords[(n*7+i+2)%len(standinWords)]}, " ")
	}
	blocks := []map[string]any{
		{"kind": "paragraph", "text": fmt.Sprintf("Section %d says what it covers about %s%s.", n, w(0), cite)},
		{"kind": "bullets", "items": []string{"The " + w(1), "The " + w(2) + cite}},
	}
	if n >= 2 {
		header := []string{"Name", "Value"}
		if n == 2 && strings.Contains(subject, "too wide") && len(r.Messages) <= 2 {
			header = []string{"Characteristically", "Internationalisation", "Telecommunications", "Incomprehensibilities", "Counterrevolutionaries", "Electroencephalograph"}
		}
		row := make([]string, len(header))
		for i := range row {
			row[i] = strconv.Itoa(i + n)
		}
		blocks = append(blocks, map[string]any{"kind": "table", "caption": "Made-up values" + cite, "header": header, "rows": [][]string{row}})
	}
	if strings.Contains(task, "It has one figure block") {
		blocks = append(blocks, map[string]any{"kind": "figure", "caption": "Made-up figures", "figure": map[string]any{"type": "line_chart", "alt": "Values rise.",
			"spec": map[string]any{"x_axis": map[string]any{"label": "Week", "unit": "weeks"}, "series": []map[string]any{{"label": "Bees", "points": [][]float64{{0, 1}, {1, 3}, {2, 4}}}}}}})
	}
	if strings.Contains(task, "It has one picture block") {
		blocks = append(blocks, map[string]any{"kind": "picture", "caption": "A beehive", "alt": "A beehive in a meadow"})
	}
	heading := fmt.Sprintf("Section %d of the stand-in", n)
	if h := sectionHeading.FindStringSubmatch(task); h != nil {
		heading = h[1]
	}
	return Reply{Text: mustJSON(map[string]any{"heading": heading, "blocks": blocks})}
}

var (
	sectionsAsked   = regexp.MustCompile(`(?:about|exactly) (\d+) sections`)
	missingSections = regexp.MustCompile(`Write the outline's missing (\d+) section lines, for sections (\d+) to (\d+)`)
	sectionAsked    = regexp.MustCompile(`Write section (\d+) in full`)
	sectionHeading  = regexp.MustCompile(`\{"heading": "((?:[^"\\]|\\.)*)", "blocks"`)
)

// sleepFor waits n times SlowSlide: part n of a slow presentation or
// report.
func sleepFor(n int) { time.Sleep(time.Duration(n) * SlowSlide) }

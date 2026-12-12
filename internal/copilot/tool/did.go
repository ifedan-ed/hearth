package tool

import "strings"

// What a step did, for the one quiet line that stands for an answer's
// activity in the chat ("Searched PubMed, read 4 papers · 12 s";
// web/src/screens/copilot/activity.ts joins the phrases). The phrases are
// made here from each tool's Title, so a new tool needs nothing more than
// its title in the imperative ("Read a paper"); a title whose first word
// is no verb in pastTense fails TestEveryToolSaysWhatItDid
// (tools/all_test.go), and its tool then sets DidOne.
//
// Two forms: one for a single call ("read a paper") and one for several,
// with # where the count goes ("read # papers"). A title without an
// article counts nothing ("searched PubMed" however often it searched),
// and its second form is empty.

// pastTense is the past tense of the verbs tool titles begin with.
var pastTense = map[string]string{
	"add": "added", "answer": "answered", "cancel": "cancelled", "chart": "charted", "update": "updated", "change": "changed", "complete": "completed",
	"copy": "copied", "delete": "deleted", "draw": "drew", "edit": "edited", "fill": "filled", "forward": "forwarded",
	"invite": "invited", "list": "listed", "load": "loaded", "look": "looked", "make": "made", "move": "moved",
	"read": "read", "redraw": "redrew", "remove": "removed", "rename": "renamed", "reply": "replied", "save": "saved", "search": "searched",
	"send": "sent", "share": "shared", "sort": "sorted", "tag": "tagged", "write": "wrote",
}

// nounEnds are the words that end the counted noun's phrase: "a PDF for
// signing" counts PDFs, "a page of a book" pages.
var nounEnds = map[string]bool{"for": true, "to": true, "of": true, "in": true, "with": true, "from": true}

// Did is what the tool did, in the two forms above; both empty for a
// quiet tool (Quiet: housekeeping such as loading more tools, which the
// line leaves out) and when the title's verb is unknown.
func (t *Tool) Did() (one, many string) {
	if t.Quiet {
		return "", ""
	}
	if t.DidOne != "" {
		return t.DidOne, t.DidMany
	}
	return didOf(t.Title)
}

// didOf turns an imperative title into the two past-tense forms: each
// verb (the first word, and one after "or") into its past tense, and for
// the second form the article before the first noun into # and that
// noun into its plural.
func didOf(title string) (one, many string) {
	words := strings.Fields(title)
	if len(words) == 0 {
		return "", ""
	}
	out := make([]string, len(words))
	copy(out, words)
	for i, w := range words {
		if i == 0 || words[i-1] == "or" {
			p, ok := pastTense[strings.ToLower(w)]
			if !ok {
				if i == 0 {
					return "", ""
				}
				continue
			}
			out[i] = p
		}
	}
	one = strings.Join(out, " ")
	for i, w := range out {
		if w != "a" && w != "an" {
			continue
		}
		last := i + 1
		for last+1 < len(out) && !nounEnds[out[last+1]] {
			last++
		}
		if last >= len(out) {
			break
		}
		plural := make([]string, 0, len(out))
		plural = append(plural, out[:i]...)
		plural = append(plural, "#")
		plural = append(plural, out[i+1:last]...)
		plural = append(plural, pluralOf(out[last]))
		plural = append(plural, out[last+1:]...)
		many = strings.Join(plural, " ")
		break
	}
	return one, many
}

// pluralOf is an English noun's regular plural, which every counted
// noun in the titles takes ("message", "PDF", "infographic").
func pluralOf(w string) string {
	lw := strings.ToLower(w)
	switch {
	case strings.HasSuffix(lw, "s"), strings.HasSuffix(lw, "x"), strings.HasSuffix(lw, "ch"), strings.HasSuffix(lw, "sh"):
		return w + "es"
	case strings.HasSuffix(lw, "y") && len(lw) > 1 && !strings.ContainsRune("aeiou", rune(lw[len(lw)-2])):
		return w[:len(w)-1] + "ies"
	}
	return w + "s"
}

package doc

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// keptWhole reads src in good time and finds its first line in what is
// written back.
func keptWhole(t *testing.T, name, src string) {
	t.Helper()
	done := make(chan *Node, 1)
	go func() { done <- ParseMarkdown([]byte(src)) }()
	select {
	case d := <-done:
		if line, _, _ := strings.Cut(src, "\n"); !strings.Contains(Markdown(d), line) {
			t.Errorf("%s: the line is not kept whole", name)
		}
	case <-time.After(20 * time.Second):
		t.Errorf("%s: still reading", name)
	}
}

// A page of nothing but nested quotes or lists is read in no time, and
// its line is kept whole (as source, deeper than maxDepth).
func TestDeepNesting(t *testing.T) {
	for name, src := range map[string]string{
		"quotes": strings.Repeat(">", 100_000) + " a\n",
		"lists":  strings.Repeat("- ", 100_000) + "a\n",
		"both":   strings.Repeat("> - ", 50_000) + "a\n\nlast\n",
	} {
		keptWhole(t, name, src)
	}
}

// Emphasis nested without end is kept as source too, wherever the line
// stands: reading it used up the stack, which ends the process.
func TestDeepInlines(t *testing.T) {
	deep := strings.Repeat("*a ", 400_000) + strings.Repeat("b* ", 400_000) + "c"
	for name, src := range map[string]string{
		"paragraph": deep + "\n",
		"heading":   "# " + deep + "\n",
		"link":      "[" + deep + "](https://example.org)\n",
		"list":      "- " + deep + "\n",
		"table":     "| " + deep + " |\n| --- |\n",
	} {
		keptWhole(t, name, src)
	}
}

// A line of openings that nothing closes is read in no time, and whole.
func TestNothingCloses(t *testing.T) {
	for name, src := range map[string]string{
		"math":          strings.Repeat("$a ", 300_000) + "\n",
		"math blocks":   "a " + strings.Repeat("$$a ", 300_000) + "\n",
		"both":          "a " + strings.Repeat("$$a $b ", 200_000) + "\n",
		"fields":        strings.Repeat("(a:: ", 200_000) + "\n",
		"wrong bracket": strings.Repeat("(a:: ", 200_000) + "]\n",
		"tags":          strings.Repeat("<u>", 100_000) + "a\n",
	} {
		line := strings.TrimSpace(src)
		done := make(chan string, 1)
		go func() { done <- PlainText(ParseMarkdown([]byte(src))) }()
		select {
		case got := <-done:
			if name != "tags" && strings.TrimSpace(got) != line {
				t.Errorf("%s: the line is not read whole", name)
			}
		case <-time.After(20 * time.Second):
			t.Errorf("%s: still reading", name)
		}
	}
	// What does close on such a line is still found.
	for src, want := range map[string]string{
		"$5 and $6 and %%note%%\n":              "%%note%%",
		"x $$b c $d$\n":                         "$b c $d$",
		"[a:: b (c:: d) and [g:: h]\n":          "(c:: d) [g:: h]",
		"x $a\ny $b$ and [due:: 1\n[due:: 2]\n": "$b$ [due:: 2]",
	} {
		var got []string
		Walk(ParseMarkdown([]byte(src)), func(n *Node) {
			if n.Type == "markdownInline" {
				got = append(got, n.Attrs["source"].(string))
			}
		})
		if strings.Join(got, " ") != want {
			t.Errorf("%q: %q, want %q", src, got, want)
		}
	}
}

// A long table with one cell too many is looked through word by word for
// what it would lose, in good time.
func TestStrayPipeInLongTable(t *testing.T) {
	var b strings.Builder
	b.WriteString("| a | b |\n| --- | --- |\n")
	for i := range 150_000 {
		b.WriteString("| w" + strconv.Itoa(2*i) + " | w" + strconv.Itoa(2*i+1) + " |\n")
	}
	keptWhole(t, "table", b.String()+"| x | y | onlyhere |\n")
}

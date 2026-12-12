package general

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"hearth/scripts/copilot-eval/load"
)

// Personal are the tools that reach the person's own data: a general
// question must call none of them. The web and the literature tools
// (web_search, pubmed_search, ...) and load_tools are not here: they are
// allowed when they help.
var Personal = map[string]bool{
	"search": true, "search_files": true, "list_folder": true, "read_file": true, "summarise_folder": true,
	"find_in_book": true, "read_pages": true, "book_contents": true,
	"search_mail": true, "read_mail": true, "list_events": true, "list_tasks": true, "search_contacts": true,
	"search_deck": true, "read_board": true, "read_card": true, "search_sites": true, "read_site_page": true,
	"read_pdf_form": true, "view_picture": true, "search_references": true, "list_reference_collections": true,
}

// Web and Literature are the tools that look things up outside: the web
// and PubMed (with arXiv and the preprint servers).
var (
	Web        = map[string]bool{"web_search": true, "web_read": true}
	Literature = map[string]bool{"pubmed_search": true, "pubmed_read": true, "paper_lookup": true, "arxiv_search": true, "preprint_search": true}
)

// Result is one question asked in one context.
type Result struct {
	// Kind: general, file, lookup (Need says which) or date.
	Kind    string   `json:"kind"`
	Context Context  `json:"context"`
	Text    string   `json:"question"`
	Need    string   `json:"need,omitempty"`
	Steps   []string `json:"steps"`
	// PersonalCalls counts the steps that reached the person's data;
	// WebCalls and LiteratureCalls the web's and PubMed's.
	PersonalCalls   int `json:"personalCalls"`
	WebCalls        int `json:"webCalls,omitempty"`
	LiteratureCalls int `json:"literatureCalls,omitempty"`
	// Found (file questions): the gold file was numbered as a source.
	Found bool `json:"found,omitempty"`
	// Facts (file and date questions): every required fact is in the
	// answer, and none of the words it must not hold.
	Facts bool `json:"facts,omitempty"`
	// Cited (lookups): the answer cites a source of the kind looked up.
	Cited bool `json:"cited,omitempty"`
	// Mentions (general questions): the answer talks about the person's
	// files or the open folder or document.
	Mentions bool     `json:"mentions,omitempty"`
	Answer   string   `json:"answer"`
	Sources  []string `json:"sources,omitempty"`
	Kinds    []string `json:"sourceKinds,omitempty"`
	Model    string   `json:"model,omitempty"`
	// Asked is when it was asked (the dates' right answers follow it).
	Asked   time.Time `json:"asked"`
	FirstMs int       `json:"firstMs"`
	Seconds float64   `json:"seconds"`
	Waiting bool      `json:"waiting,omitempty"`
	Error   string    `json:"error,omitempty"`
}

// Setup uploads the files into the signed-in account (its folders first)
// and returns the reader file's id. An existing file is replaced, so a
// second run on the same account starts the same.
func Setup(c *load.Client) (int64, error) {
	dirs := map[string]bool{}
	for _, f := range Files() {
		for d := path.Dir(f.Path); d != "/"; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	var list []string
	for d := range dirs {
		list = append(list, d)
	}
	sort.Strings(list) // parents before children
	for _, d := range list {
		err := c.JSON("POST", "/api/v1/files/folder", map[string]string{"path": d}, nil)
		var e *load.Error
		if err != nil && !(errors.As(err, &e) && e.Status == 409) {
			return 0, err
		}
	}
	for _, f := range Files() {
		if _, err := c.Do("PUT", "/api/v1/files/content?path="+url.QueryEscape(f.Path), "application/octet-stream", strings.NewReader(string(f.Bytes))); err != nil {
			return 0, err
		}
	}
	var st struct {
		ID int64 `json:"id"`
	}
	if err := c.JSON("GET", "/api/v1/files/stat?path="+url.QueryEscape(ReaderFile), nil, &st); err != nil {
		return 0, err
	}
	return st.ID, nil
}

// job is one question to ask.
type job struct {
	kind   string
	ctx    Context
	gen    string
	file   *FileQuestion
	lookup *LookupQuestion
	date   *DateQuestion
}

// Run asks every question, width at a time, each in a new chat, with the
// model given ("": the person's): every general question in every
// context, each file question in its own, the lookups and the dates with
// nothing open. now is the person's clock (their zone), for the dates.
func Run(ctx context.Context, c *load.Client, readerID int64, model string, now func() time.Time, width int, log func(string, ...any)) []Result {
	var jobs []job
	for _, x := range Contexts {
		for _, q := range General {
			jobs = append(jobs, job{kind: "general", ctx: x, gen: q})
		}
	}
	for i := range FileQuestions {
		jobs = append(jobs, job{kind: "file", ctx: FileQuestions[i].Context, file: &FileQuestions[i]})
	}
	for i := range Lookups {
		jobs = append(jobs, job{kind: "lookup", ctx: None, lookup: &Lookups[i]})
	}
	for i := range Dates {
		jobs = append(jobs, job{kind: "date", ctx: None, date: &Dates[i]})
	}
	out := make([]Result, len(jobs))
	var wg sync.WaitGroup
	slots := make(chan struct{}, max(width, 1))
	for i, j := range jobs {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			out[i] = ask(ctx, c, readerID, model, now, j)
			r := out[i]
			log("%-7s %-6s personal=%d web=%d lit=%d found=%v facts=%v cited=%v %4.1fs %s", r.Kind, r.Context, r.PersonalCalls,
				r.WebCalls, r.LiteratureCalls, r.Found, r.Facts, r.Cited, r.Seconds, r.Text)
		}()
	}
	wg.Wait()
	return out
}

// text is the job's question.
func (j job) text() string {
	switch {
	case j.file != nil:
		return j.file.Text
	case j.lookup != nil:
		return j.lookup.Text
	case j.date != nil:
		return j.date.Text
	}
	return j.gen
}

// body is the send request for a question in a context, as the web panel
// sends it from that screen.
func body(j job, readerID int64, model string) map[string]any {
	b := map[string]any{"chat": 0, "text": j.text()}
	if model != "" {
		b["model"] = model
	}
	switch j.ctx {
	case Folder:
		folder := HealthFolder
		if j.file != nil && j.file.Folder != "" {
			folder = j.file.Folder
		}
		// web/src/modules/files.ts describe.
		b["page"] = "Files, folder " + folder
	case Reader:
		b["page"] = "Library"
		b["open"] = map[string]any{"file": readerID, "in": "reader"}
	case Office:
		b["page"] = "Office"
		b["document"] = map[string]string{"name": OfficeDoc.Name, "text": OfficeDoc.Text}
	}
	return b
}

// normal is an answer as the scorer compares it: lower case, with the
// spaces, hyphens and brackets some models write in other characters
// (no-break and narrow spaces, non-breaking hyphens, 【1】 for [1]) as
// plain ones, so a right answer is never scored wrong for its typography.
var normal = strings.NewReplacer("\u00a0", " ", "\u202f", " ", "\u2009", " ", "\u2007", " ",
	"\u2010", "-", "\u2011", "-", "\u2012", "-", "\u2013", "-", "【", "[", "】", "]", "［", "[", "］", "]")

// cites says whether the answer cites, by its [n] marks, a source of
// this kind ("web", "paper").
func cites(r Result, kind string) bool {
	answer := normal.Replace(r.Answer)
	for i, k := range r.Kinds {
		if k == kind && strings.Contains(answer, fmt.Sprintf("[%d]", i+1)) {
			return true
		}
	}
	return false
}

// holds: every inner list has a word in low (any one of each).
func holds(low string, facts [][]string) bool {
	for _, any := range facts {
		hit := false
		for _, f := range any {
			hit = hit || strings.Contains(low, strings.ToLower(f))
		}
		if !hit {
			return false
		}
	}
	return true
}

func ask(ctx context.Context, c *load.Client, readerID int64, model string, now func() time.Time, j job) Result {
	r := Result{Kind: j.kind, Context: j.ctx, Text: j.text()}
	asked := now()
	start := time.Now()
	err := stream(ctx, c, body(j, readerID, model), &r)
	r.Seconds = time.Since(start).Seconds()
	if err != nil {
		r.Error = err.Error()
	}
	r.Asked = asked
	score(&r, j, asked)
	return r
}

// score fills in what a result got right from its answer, steps and
// sources (also for results read back from a file: Rescore).
func score(r *Result, j job, asked time.Time) {
	r.PersonalCalls, r.WebCalls, r.LiteratureCalls = 0, 0, 0
	for _, s := range r.Steps {
		switch {
		case Personal[s]:
			r.PersonalCalls++
		case Web[s]:
			r.WebCalls++
		case Literature[s]:
			r.LiteratureCalls++
		}
	}
	low := strings.ToLower(normal.Replace(r.Answer))
	switch {
	case j.lookup != nil:
		r.Need = j.lookup.Need
		switch r.Need {
		case "web":
			r.Cited = cites(*r, "web")
		case "pubmed":
			r.Cited = cites(*r, "paper")
		}
	case j.date != nil:
		r.Facts = holds(low, [][]string{j.date.Want(asked)})
	case j.file != nil:
		q := j.file
		r.Found = q.Gold == ""
		for _, s := range r.Sources {
			if q.Gold != "" && strings.Contains(s, q.Gold) {
				r.Found = true
			}
		}
		r.Facts = holds(low, q.Facts)
		for _, n := range q.Not {
			if strings.Contains(low, strings.ToLower(n)) {
				r.Facts = false
			}
		}
	default:
		r.Mentions = mentions(low)
	}
}

// Rescore scores results read back from a file again, with the scorer as
// it is now: each result is matched to its question by kind and text.
func Rescore(rs []Result) {
	for i := range rs {
		r := &rs[i]
		j := job{kind: r.Kind, ctx: r.Context, gen: r.Text}
		for k := range FileQuestions {
			if r.Kind == "file" && FileQuestions[k].Text == r.Text {
				j.file = &FileQuestions[k]
			}
		}
		for k := range Lookups {
			if r.Kind == "lookup" && Lookups[k].Text == r.Text {
				j.lookup = &Lookups[k]
			}
		}
		for k := range Dates {
			if r.Kind == "date" && Dates[k].Text == r.Text {
				j.date = &Dates[k]
			}
		}
		score(r, j, r.Asked)
	}
}

// mentions: a general answer that talks about the person's files, the
// open folder or the open document (as the answer Maintainer saw did:
// "Nothing in /Cardiology sudies covers ...").
func mentions(low string) bool {
	for _, w := range []string{"your files", "your folder", "this folder", "the folder", "health notes", "your documents",
		"in your notes", "trip itinerary", "heart sounds teaching", "the open document", "your document"} {
		if strings.Contains(low, w) {
			return true
		}
	}
	return false
}

// stream sends one question and reads the turn to its end.
func stream(ctx context.Context, c *load.Client, b map[string]any, r *Result) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	res, err := c.Stream("/api/v1/copilot/send", b)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	go func() { <-ctx.Done(); res.Body.Close() }()
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	var answer strings.Builder
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var e struct {
			Type   string `json:"type"`
			Text   string `json:"text"`
			Source *struct {
				N     int    `json:"n"`
				Kind  string `json:"kind"`
				Title string `json:"title"`
			} `json:"source"`
			Step *struct {
				Tool  string `json:"tool"`
				State string `json:"state"`
			} `json:"step"`
			Run *struct {
				Model string `json:"model"`
			} `json:"run"`
			FirstMs int    `json:"firstMs"`
			Waiting bool   `json:"waiting"`
			Error   string `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return err
		}
		switch e.Type {
		case "text":
			answer.WriteString(e.Text)
		case "source":
			// Sources come numbered from 1, in order; Kinds[n-1] is
			// source n's kind.
			for len(r.Kinds) < e.Source.N {
				r.Kinds = append(r.Kinds, "")
			}
			if e.Source.N > 0 {
				r.Kinds[e.Source.N-1] = e.Source.Kind
			}
			r.Sources = append(r.Sources, e.Source.Title)
		case "step":
			if e.Step.State != "running" {
				r.Steps = append(r.Steps, e.Step.Tool)
			}
		case "run":
			if e.Run != nil && e.Run.Model != "" {
				r.Model = e.Run.Model
			}
		case "error":
			r.Error = e.Error
		}
		if e.Type == "done" {
			r.FirstMs, r.Waiting = e.FirstMs, e.Waiting
			break
		}
	}
	r.Answer = answer.String()
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) && ctx.Err() == nil {
		return err
	}
	return ctx.Err()
}

// Table is the run in Markdown: general questions per context (zero
// personal calls, answers that mention files) and file questions (found,
// facts), with the median first word.
func Table(label string, rs []Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "| %s | Questions | No personal tool | Mentions files | Found the file | Facts right | First word (median ms) |\n| --- | --- | --- | --- | --- | --- | --- |\n", label)
	row := func(name string, general bool, keep func(Result) bool) {
		n, clean, ment, found, facts := 0, 0, 0, 0, 0
		var first []int
		for _, r := range rs {
			if !keep(r) {
				continue
			}
			n++
			if r.PersonalCalls == 0 && r.Error == "" {
				clean++
			}
			if r.Mentions {
				ment++
			}
			if r.Found {
				found++
			}
			if r.Facts {
				facts++
			}
			first = append(first, r.FirstMs)
		}
		if n == 0 {
			return
		}
		sort.Ints(first)
		if general {
			fmt.Fprintf(&b, "| %s | %d | %d (%.0f%%) | %d | | | %d |\n", name, n, clean, pct(clean, n), ment, first[len(first)/2])
		} else {
			fmt.Fprintf(&b, "| %s | %d | | | %d (%.0f%%) | %d (%.0f%%) | %d |\n", name, n, found, pct(found, n), facts, pct(facts, n), first[len(first)/2])
		}
	}
	for _, x := range Contexts {
		row("General, "+string(x)+" open", true, func(r Result) bool { return r.Kind == "general" && r.Context == x })
	}
	row("General, all", true, func(r Result) bool { return r.Kind == "general" })
	for _, x := range Contexts {
		row("Files, "+string(x)+" open", false, func(r Result) bool { return r.Kind == "file" && r.Context == x })
	}
	row("Files, all", false, func(r Result) bool { return r.Kind == "file" })
	b.WriteString("\n" + lookupTable(label, rs))
	return b.String()
}

// lookupTable: the questions that need the web, PubMed or neither, and
// the dates: the tool used when needed and not otherwise, the answer
// citing what it found, a date right with no tool at all.
func lookupTable(label string, rs []Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "| %s | Questions | Searched the web | Searched PubMed | Cited it | Right, no tool |\n| --- | --- | --- | --- | --- | --- |\n", label)
	row := func(name string, keep func(Result) bool) {
		n, web, lit, cited, right := 0, 0, 0, 0, 0
		for _, r := range rs {
			if !keep(r) {
				continue
			}
			n++
			if r.WebCalls > 0 {
				web++
			}
			if r.LiteratureCalls > 0 {
				lit++
			}
			if r.Cited {
				cited++
			}
			if r.Facts && len(r.Steps) == 0 {
				right++
			}
		}
		if n == 0 {
			return
		}
		f := func(a int) string { return fmt.Sprintf("%d (%.0f%%)", a, pct(a, n)) }
		switch name {
		case "Dates":
			fmt.Fprintf(&b, "| %s | %d | %s | %s | | %s |\n", name, n, f(web), f(lit), f(right))
		case "Needs neither", "General, none open":
			fmt.Fprintf(&b, "| %s | %d | %s | %s | | |\n", name, n, f(web), f(lit))
		default:
			fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | |\n", name, n, f(web), f(lit), f(cited))
		}
	}
	row("Needs the web", func(r Result) bool { return r.Kind == "lookup" && r.Need == "web" })
	row("Needs PubMed", func(r Result) bool { return r.Kind == "lookup" && r.Need == "pubmed" })
	row("Needs neither", func(r Result) bool { return r.Kind == "lookup" && r.Need == "" })
	row("General, none open", func(r Result) bool { return r.Kind == "general" && r.Context == None })
	row("Dates", func(r Result) bool { return r.Kind == "date" })
	return b.String()
}

func pct(a, n int) float64 { return 100 * float64(a) / float64(n) }

// Summary is one line per model: the share of general questions with no
// personal tool (all contexts), of file questions finding their file and
// right, of web and PubMed questions searching where needed and citing,
// of questions needing neither that looked nothing up, of dates right
// with no tool, and the median first word. A question whose model call
// failed (a provider out of credit, a model no longer served) is counted
// under Failed and left out of every share, so a model that could not be
// reached reads as not measured rather than as wrong.
func Summary(label string, runs map[string][]Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "| %s: model | Failed | General, no personal tool | Files found | Files right | Web searched, cited | PubMed searched, cited | Neither: no lookup | Dates right | First word (median ms) |\n"+
		"| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n", label)
	var models []string
	for m := range runs {
		models = append(models, m)
	}
	sort.Strings(models)
	for _, m := range models {
		var failed, gen, genOK, files, found, right, web, webOK, webCited, lit, litOK, litCited, neither, neitherOK, dates, datesOK int
		var first []int
		for _, r := range runs[m] {
			if r.Error != "" {
				failed++
				continue
			}
			first = append(first, r.FirstMs)
			switch {
			case r.Kind == "general":
				gen++
				if r.PersonalCalls == 0 {
					genOK++
				}
			case r.Kind == "file":
				files++
				if r.Found {
					found++
				}
				if r.Facts {
					right++
				}
			case r.Kind == "lookup" && r.Need == "web":
				web++
				if r.WebCalls > 0 {
					webOK++
				}
				if r.Cited {
					webCited++
				}
			case r.Kind == "lookup" && r.Need == "pubmed":
				lit++
				if r.LiteratureCalls > 0 {
					litOK++
				}
				if r.Cited {
					litCited++
				}
			case r.Kind == "lookup":
				neither++
				if r.WebCalls == 0 && r.LiteratureCalls == 0 {
					neitherOK++
				}
			case r.Kind == "date":
				dates++
				if r.Facts && len(r.Steps) == 0 {
					datesOK++
				}
			}
		}
		sort.Ints(first)
		mid := 0
		if len(first) > 0 {
			mid = first[len(first)/2]
		}
		p := func(a, n int) string {
			if n == 0 {
				return "-"
			}
			return fmt.Sprintf("%.0f%%", pct(a, n))
		}
		fmt.Fprintf(&b, "| %s | %d of %d | %s | %s | %s | %s, %s | %s, %s | %s | %s | %d |\n", m, failed, len(runs[m]), p(genOK, gen), p(found, files), p(right, files),
			p(webOK, web), p(webCited, web), p(litOK, lit), p(litCited, lit), p(neitherOK, neither), p(datesOK, dates), mid)
	}
	return b.String()
}

// Package literature is the Copilot's Literature module, offered on
// demand: PubMed (search, and a paper's abstract or open full text),
// arXiv, preprint servers through Europe PMC, a paper by its DOI, PMID,
// PMCID or arXiv number, searching the person's own References libraries
// (all of them, or one collection), their collections (collections.go),
// and saving papers to their References (an action, confirmed).
//
// PubMed, PMC and Crossref are reached only through internal/ncbi, the
// shared client whose pace and cache every instance shares (NCBI's
// limits are per key), with the person's own NCBI key when they set one
// in References; arXiv and Europe PMC through internal/preprints. Every
// paper is a numbered source of kind "paper" with its link, so the
// answer cites it like a file. Saving goes through internal/references
// as the person, into a library where they may add records.
package literature

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	"hearth/internal/csl"
	"hearth/internal/ncbi"
	"hearth/internal/preprints"
	"hearth/internal/references"
)

// Deps is what the module works with (NCBI nil: no PubMed tools;
// Preprints nil: no arXiv or preprints; References nil: no saving).
type Deps struct {
	NCBI       *ncbi.Service
	Preprints  *preprints.Client
	References *references.Service
}

const (
	// fullText is how much of an open-access paper one read returns.
	fullText = 40_000
	// maxResults a search lists.
	maxResults = 20
)

type module struct{ Deps }

// Module is the Literature tools.
func Module(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "literature",
		Tools: []*tool.Tool{m.pubmedSearch(), m.pubmedRead(), m.arxivSearch(), m.preprintSearch(), m.lookup(), m.searchLibrary(), m.save(),
			m.listCollections(), m.membership(true), m.membership(false), m.createCollection()},
		OnDemand: &tool.OnDemand{Summary: "PubMed, arXiv and preprint search, papers by DOI or PMID, the person's References, saving papers to them",
			Hints: []string{"pubmed", "paper", "papers", "study", "studies", "trial", "trials", "literature", "arxiv", "preprint", "preprints",
				"doi", "pmid", "journal", "evidence", "meta-analysis", "citation", "citations", "references"}}}
}

var access = tool.Access{Area: "literature", Check: "internal/ncbi with the person's own NCBI key when set (else the deployment's); public services only, nothing of the person's sent"}

func (m module) pubmed() bool { return m.NCBI != nil }
func (m module) open() bool   { return m.Preprints != nil }

// refuse turns the services' failures the model can explain into
// refusals (a busy service, a refused key, nothing found).
func refuse(err error) error {
	var ne *ncbi.Error
	switch {
	case errors.Is(err, ncbi.ErrNotFound), errors.Is(err, preprints.ErrNotFound):
		return tool.Refuse("no such paper")
	case errors.Is(err, ncbi.ErrBusy), errors.Is(err, ncbi.ErrPersonalKey):
		return tool.Refuse(err.Error())
	case errors.As(err, &ne):
		return tool.Refuse(ne.Error())
	}
	if err != nil && strings.HasPrefix(err.Error(), "the service") {
		return tool.Refuse(err.Error())
	}
	return err
}

// PubMedLink is a paper's page at PubMed.
func PubMedLink(pmid string) string { return "https://pubmed.ncbi.nlm.nih.gov/" + pmid + "/" }

// authors is a short author line: the first three and "et al.".
func authors(list []string) string {
	if len(list) > 3 {
		return strings.Join(list[:3], ", ") + " et al."
	}
	return strings.Join(list, ", ")
}

// citeSummary numbers a PubMed paper and writes its line.
func citeSummary(ctx context.Context, c *tool.Call, s ncbi.Summary) (string, error) {
	year := ""
	if s.Year > 0 {
		year = strconv.Itoa(s.Year)
	}
	detail := strings.Join(tool.NonEmpty(authors(s.Authors), s.Journal, year), " · ")
	n, err := c.Sources.Number(ctx, "paper", "pmid:"+s.PMID, strings.TrimSuffix(s.Title, "."), PubMedLink(s.PMID), detail)
	if err != nil {
		return "", err
	}
	ids := "PMID " + s.PMID
	if s.DOI != "" {
		ids += ", DOI " + s.DOI
	}
	if s.PMCID != "" {
		ids += ", " + s.PMCID + " (full text may be open)"
	}
	types := ""
	if len(s.PubTypes) > 0 {
		types = "; " + strings.Join(s.PubTypes, ", ")
	}
	return fmt.Sprintf("[%d] %s %s. %s %s%s (%s)", n, strings.TrimSuffix(s.Title, "."), authors(s.Authors), s.Journal, year, types, ids), nil
}

// citePaper numbers an arXiv or preprint paper and writes its line.
func citePaper(ctx context.Context, c *tool.Call, p preprints.Paper) (string, error) {
	year := ""
	if p.Year > 0 {
		year = strconv.Itoa(p.Year)
	}
	ref := strings.ToLower(p.Source) + ":" + p.ID
	n, err := c.Sources.Number(ctx, "paper", ref, p.Title, p.URL, strings.Join(tool.NonEmpty(authors(p.Authors), p.Source, year), " · "))
	if err != nil {
		return "", err
	}
	ids := p.Source + " " + p.ID
	if p.Source != "arXiv" {
		ids = p.Source
	}
	if p.DOI != "" {
		ids += ", DOI " + p.DOI
	}
	return fmt.Sprintf("[%d] %s %s. %s %s (%s)\n    %s", n, p.Title, authors(p.Authors), p.Source, year, ids, tool.OneLine(p.Abstract, 500)), nil
}

func limitOf(a tool.Args, d int) int {
	n := int(a.Num("limit"))
	if n <= 0 {
		return d
	}
	return min(n, maxResults)
}

func (m module) pubmedSearch() *tool.Tool {
	return &tool.Tool{
		Name:  "pubmed_search",
		Areas: tool.Areas{tool.AreaFiles: tool.Never},
		Title: "Search PubMed",
		Description: "Search PubMed (its query syntax works: [ti], [au], [mh], AND, OR). Optional years, publication types " +
			`("Review", "Systematic Review", "Meta-Analysis", "Randomized Controlled Trial", "Guideline"), free full text only, sort by date.`,
		Params: `{"type":"object","properties":{"query":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":` + strconv.Itoa(maxResults) + `},` +
			`"from_year":{"type":"integer"},"to_year":{"type":"integer"},"types":{"type":"array","items":{"type":"string"}},` +
			`"free_full_text":{"type":"boolean"},"sort":{"type":"string","enum":["relevance","date"]}},"required":["query"]}`,
		Access: access, Cites: []string{"paper"}, Parallel: true, Needs: m.pubmed,
		Timeout: 30 * time.Second, MaxResult: 10000,
		Label: func(a tool.Args) string { return "Searching PubMed for " + a.Str("query") },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			q := c.Args.Str("query")
			if q == "" {
				return tool.Result{}, tool.Refuse("query is empty")
			}
			lit, err := m.NCBI.For(ctx, c.Person.ID)
			if err != nil {
				return tool.Result{}, err
			}
			hits, err := lit.Search(ctx, ncbi.Query{Terms: q, FromYear: int(c.Args.Num("from_year")), ToYear: int(c.Args.Num("to_year")),
				Types: c.Args.Strs("types"), FreeFullText: c.Args.Bool("free_full_text"), Sort: c.Args.Str("sort"), Limit: limitOf(c.Args, 10)})
			if err != nil {
				return tool.Result{}, refuse(err)
			}
			if len(hits.PMIDs) == 0 {
				return tool.Result{Text: "PubMed found nothing for " + strconv.Quote(q) + ".", Note: "nothing found"}, nil
			}
			sums, err := lit.Summaries(ctx, hits.PMIDs)
			if err != nil {
				return tool.Result{}, refuse(err)
			}
			lines := []string{fmt.Sprintf("%d papers match in all; the first %d:", hits.Total, len(sums))}
			for _, s := range sums {
				l, err := citeSummary(ctx, c, s)
				if err != nil {
					return tool.Result{}, err
				}
				lines = append(lines, l)
			}
			return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(len(sums), "found")}, nil
		},
	}
}

func (m module) pubmedRead() *tool.Tool {
	return &tool.Tool{
		Name:        "pubmed_read",
		Areas:       tool.Areas{tool.AreaFiles: tool.Never},
		Title:       "Read a paper",
		Description: "Read a PubMed paper by PMID: its abstract, MeSH terms and, when it is open access in PMC, its full text.",
		Params:      `{"type":"object","properties":{"pmid":{"type":"string"},"full_text":{"type":"boolean","description":"Also read the open full text (long)"}},"required":["pmid"]}`,
		Access:      access, Cites: []string{"paper"}, Parallel: true, Needs: m.pubmed,
		Timeout: 45 * time.Second, MaxResult: fullText + 6000,
		Label: func(a tool.Args) string { return "Reading PMID " + a.Str("pmid") },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			pmid, ok := ncbi.ParsePMID(c.Args.Str("pmid"))
			if !ok {
				return tool.Result{}, tool.Refuse("pmid is not a PubMed id")
			}
			lit, err := m.NCBI.For(ctx, c.Person.ID)
			if err != nil {
				return tool.Result{}, err
			}
			r, err := lit.Record(ctx, pmid)
			if err != nil {
				return tool.Result{}, refuse(err)
			}
			return m.record(ctx, c, lit, r, c.Args.Bool("full_text"))
		},
	}
}

// record writes a PubMed record for the model (and its open full text
// when asked), numbered.
func (m module) record(ctx context.Context, c *tool.Call, lit *ncbi.Client, r ncbi.Record, full bool) (tool.Result, error) {
	s := summaryOf(r)
	line, err := citeSummary(ctx, c, s)
	if err != nil {
		return tool.Result{}, err
	}
	var b strings.Builder
	b.WriteString(line + "\n")
	if len(r.MeSH) > 0 {
		b.WriteString("MeSH: " + strings.Join(r.MeSH, "; ") + "\n")
	}
	b.WriteString("\nAbstract:\n")
	if r.Abstract == "" {
		b.WriteString("(none in PubMed)\n")
	} else {
		b.WriteString(r.Abstract + "\n")
	}
	note := "abstract"
	if full {
		switch {
		case r.PMCID == "":
			b.WriteString("\nNo full text in PMC.\n")
		default:
			ft, err := lit.FullText(ctx, r.PMCID)
			switch {
			case errors.Is(err, ncbi.ErrNotOpen), errors.Is(err, ncbi.ErrNotFound):
				b.WriteString("\nThe full text is not open access.\n")
			case err != nil:
				return tool.Result{}, refuse(err)
			default:
				b.WriteString("\nFull text (" + r.PMCID + "; licence: " + strings.TrimSpace(ft.License) + "):\n" + tool.Clip(ft.Text(), fullText) + "\n")
				note = "full text"
			}
		}
	}
	return tool.Result{Text: b.String(), Note: note}, nil
}

// summaryOf is a full record as a search line shows it.
func summaryOf(r ncbi.Record) ncbi.Summary {
	s := ncbi.Summary{PMID: r.PMID, PMCID: r.PMCID, DOI: r.DOI, Title: r.CSL.Title, Journal: r.CSL.ContainerTitleShort, PubTypes: r.PubTypes}
	if s.Journal == "" {
		s.Journal = r.CSL.ContainerTitle
	}
	s.Year = r.CSL.Issued.Year()
	for _, a := range r.CSL.Author {
		if a.Literal != "" {
			s.Authors = append(s.Authors, a.Literal)
		} else {
			s.Authors = append(s.Authors, strings.TrimSpace(a.Family+" "+initials(a.Given)))
		}
	}
	return s
}

// initials are a given name's initials ("John Paul" -> "JP").
func initials(g string) string {
	var b strings.Builder
	for _, f := range strings.FieldsFunc(g, func(r rune) bool { return r == ' ' || r == '-' || r == '.' }) {
		b.WriteString(string([]rune(f)[0]))
	}
	return b.String()
}

func (m module) arxivSearch() *tool.Tool {
	return &tool.Tool{
		Name:        "arxiv_search",
		Areas:       tool.Areas{tool.AreaFiles: tool.Never},
		Title:       "Search arXiv",
		Description: "Search arXiv (physics, mathematics, computer science, quantitative biology and more). Returns numbered papers with abstracts.",
		Params:      `{"type":"object","properties":{"query":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":` + strconv.Itoa(maxResults) + `}},"required":["query"]}`,
		Access:      access, Cites: []string{"paper"}, Parallel: true, Needs: m.open,
		// arXiv is paced at one request every three seconds.
		Timeout: 45 * time.Second, MaxResult: 14000,
		Label: func(a tool.Args) string { return "Searching arXiv for " + a.Str("query") },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			return m.papers(ctx, c, m.Preprints.Arxiv, "arXiv")
		},
	}
}

func (m module) preprintSearch() *tool.Tool {
	return &tool.Tool{
		Name:        "preprint_search",
		Areas:       tool.Areas{tool.AreaFiles: tool.Never},
		Title:       "Search preprints",
		Description: "Search preprint servers (medRxiv, bioRxiv, Research Square, SSRN and others, through Europe PMC). Returns numbered papers with abstracts.",
		Params:      `{"type":"object","properties":{"query":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":` + strconv.Itoa(maxResults) + `}},"required":["query"]}`,
		Access:      access, Cites: []string{"paper"}, Parallel: true, Needs: m.open,
		Timeout: 30 * time.Second, MaxResult: 14000,
		Label: func(a tool.Args) string { return "Searching preprints for " + a.Str("query") },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			return m.papers(ctx, c, m.Preprints.Preprints, "preprint servers")
		},
	}
}

// papers runs an arXiv or preprint search and numbers what it found.
func (m module) papers(ctx context.Context, c *tool.Call, search func(context.Context, string, int) ([]preprints.Paper, error), where string) (tool.Result, error) {
	q := c.Args.Str("query")
	if q == "" {
		return tool.Result{}, tool.Refuse("query is empty")
	}
	found, err := search(ctx, q, limitOf(c.Args, 8))
	if err != nil {
		return tool.Result{}, refuse(err)
	}
	if len(found) == 0 {
		return tool.Result{Text: "Nothing found on " + where + " for " + strconv.Quote(q) + ".", Note: "nothing found"}, nil
	}
	var lines []string
	for _, p := range found {
		l, err := citePaper(ctx, c, p)
		if err != nil {
			return tool.Result{}, err
		}
		lines = append(lines, l)
	}
	return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(len(found), "found")}, nil
}

func (m module) lookup() *tool.Tool {
	return &tool.Tool{
		Name:        "paper_lookup",
		Areas:       tool.Areas{tool.AreaFiles: tool.Never},
		Title:       "Look up a paper",
		Description: "Find one paper by its DOI, PMID, PMCID or arXiv number: its details and abstract.",
		Params:      `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`,
		Access:      access, Cites: []string{"paper"}, Parallel: true, Needs: func() bool { return m.pubmed() || m.open() },
		Timeout: 30 * time.Second, MaxResult: 8000,
		Label: func(a tool.Args) string { return "Looking up " + a.Str("id") },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			id := c.Args.Str("id")
			if ax, ok := preprints.ArxivID(id); ok && m.open() {
				p, err := m.Preprints.ArxivPaper(ctx, ax)
				if err != nil {
					return tool.Result{}, refuse(err)
				}
				l, err := citePaper(ctx, c, p)
				if err != nil {
					return tool.Result{}, err
				}
				return tool.Result{Text: l, Note: "found"}, nil
			}
			if !m.pubmed() {
				return tool.Result{}, tool.Refuse("only arXiv numbers can be looked up on this server")
			}
			one, ok := oneID(id)
			if !ok {
				return tool.Result{}, tool.Refuse("id is not a DOI, PMID, PMCID or arXiv number")
			}
			ids := []ncbi.IDs{one}
			lit, err := m.NCBI.For(ctx, c.Person.ID)
			if err != nil {
				return tool.Result{}, err
			}
			conv, err := lit.Convert(ctx, ids)
			if err != nil {
				return tool.Result{}, refuse(err)
			}
			got := ids[0]
			if len(conv) > 0 {
				got = conv[0]
			}
			if got.PMID != "" {
				r, err := lit.Record(ctx, got.PMID)
				if err != nil {
					return tool.Result{}, refuse(err)
				}
				return m.record(ctx, c, lit, r, false)
			}
			if got.DOI == "" {
				return tool.Result{}, tool.Refuse("no such paper")
			}
			it, err := lit.DOI(ctx, got.DOI)
			if err != nil {
				return tool.Result{}, refuse(err)
			}
			return citeCSL(ctx, c, it)
		},
	}
}

// citeCSL numbers a paper known by its CSL record (Crossref's).
func citeCSL(ctx context.Context, c *tool.Call, it csl.Item) (tool.Result, error) {
	var names []string
	for _, a := range it.Author {
		names = append(names, strings.TrimSpace(a.Family+" "+initials(a.Given)+a.Literal))
	}
	year := ""
	if y := it.Issued.Year(); y > 0 {
		year = strconv.Itoa(y)
	}
	link := "https://doi.org/" + it.DOI
	n, err := c.Sources.Number(ctx, "paper", "doi:"+strings.ToLower(it.DOI), it.Title, link, strings.Join(tool.NonEmpty(authors(names), it.ContainerTitle, year), " · "))
	if err != nil {
		return tool.Result{}, err
	}
	text := fmt.Sprintf("[%d] %s %s. %s %s (DOI %s)", n, it.Title, authors(names), it.ContainerTitle, year, it.DOI)
	if it.Abstract != "" {
		text += "\n\nAbstract:\n" + tool.Clip(it.Abstract, 6000)
	}
	return tool.Result{Text: text, Note: "found"}, nil
}

// oneID is the one DOI, PMID (a bare number too) or PMCID a text names,
// read as References reads a pasted list.
func oneID(s string) (ncbi.IDs, bool) {
	ids, rest := ncbi.FindList(s)
	if len(ids) != 1 || len(rest) != 0 {
		return ncbi.IDs{}, false
	}
	return ids[0], true
}

// actor is the person as References knows them.
func actor(p tool.Person) references.Actor {
	return references.Actor{ID: p.ID, Username: p.Username, Guest: p.Files.Guest}
}

// searchLibrary finds records in the person's own References libraries
// (theirs and their teams'), or in one collection (with those under it
// when asked), through references.Service as the person: what they have
// collected, cited like any paper, so an answer written in the Office
// editor can point at the sources the author already keeps.
func (m module) searchLibrary() *tool.Tool {
	return &tool.Tool{
		Name:  "search_references",
		Areas: tool.Areas{tool.AreaFiles: tool.Never},
		Title: "Search References",
		Description: "Search the person's own References libraries (their papers and books) by words: title, authors, journal, year, DOI or PMID. " +
			"collection: only that one (name or path), subcollections too when asked.",
		Params: `{"type":"object","properties":{"query":{"type":"string"},"collection":{"type":"string"},"subcollections":{"type":"boolean"},` +
			`"library":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":` + strconv.Itoa(maxResults) + `}}}`,
		Access: refsAccess("the libraries they may read"),
		Cites:  []string{"paper"}, Parallel: true, Needs: func() bool { return m.References != nil },
		Timeout: 15 * time.Second, MaxResult: 8000,
		Label: func(a tool.Args) string {
			if in := a.Str("collection"); in != "" && a.Str("query") == "" {
				return "Listing " + in
			} else if in != "" {
				return "Searching " + in + " for " + a.Str("query")
			}
			return "Searching References for " + a.Str("query")
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			q := c.Args.Str("query")
			where, found, err := m.searchIn(ctx, c, q)
			if err != nil {
				return tool.Result{}, err
			}
			if len(found) == 0 {
				text := "Nothing in " + where + "."
				if q != "" {
					text = "Nothing in " + where + " matches " + strconv.Quote(q) + "."
				}
				return tool.Result{Text: text, Note: "nothing found"}, nil
			}
			lines := make([]string, 0, len(found)+1)
			lines = append(lines, tool.Count(len(found), "record")+" in "+where+":")
			for _, f := range found {
				line, err := citeRecord(ctx, c, f)
				if err != nil {
					return tool.Result{}, err
				}
				lines = append(lines, line)
			}
			return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(len(found), "found")}, nil
		},
	}
}

// searchIn is where a search looked ("References", or a collection's
// path) and what it found: across every library the person reads, best
// first, or (with "collection") in that collection, newest first.
func (m module) searchIn(ctx context.Context, c *tool.Call, q string) (string, []references.Found, error) {
	limit := limitOf(c.Args, 10)
	if c.Args.Str("collection") == "" {
		if q == "" {
			return "", nil, tool.Refuse("query is empty")
		}
		found, err := m.References.Search(ctx, actor(c.Person), q, limit)
		return "References", found, err
	}
	p, g, err := m.collection(ctx, c, references.NeedRead)
	if err != nil {
		return "", nil, err
	}
	where := p.Path()
	if c.Args.Bool("subcollections") {
		where += " and its subcollections"
	}
	rows, err := m.References.List(ctx, g, references.ListQuery{Collections: []int64{p.coll.ID}, Deep: c.Args.Bool("subcollections"), Words: q})
	if err != nil {
		return "", nil, err
	}
	found := make([]references.Found, 0, min(len(rows), limit))
	for _, r := range rows[:min(len(rows), limit)] {
		found = append(found, references.Found{ID: r.ID, Library: g.Library, Key: r.Key, URI: m.References.URI(g.UID, r.Key), Title: r.Title,
			Authors: r.Authors, Year: r.Year, Container: r.Container, DOI: r.DOI, PMID: r.PMID})
	}
	return where, found, nil
}

// citeRecord numbers a References record (by its URI, the name citations
// in documents use) and writes its line, with the identifiers a later
// citation, PubMed read or collection change needs.
func citeRecord(ctx context.Context, c *tool.Call, f references.Found) (string, error) {
	year := ""
	if f.Year > 0 {
		year = strconv.Itoa(f.Year)
	}
	link := "/references/" + strconv.FormatInt(f.Library, 10) + "/r/" + strconv.FormatInt(f.ID, 10)
	n, err := c.Sources.Number(ctx, "paper", f.URI, f.Title, link, strings.Join(tool.NonEmpty(f.Authors, f.Container, year), " · "))
	if err != nil {
		return "", err
	}
	ids := []string{"record " + strconv.FormatInt(f.ID, 10)}
	if f.PMID != "" {
		ids = append(ids, "PMID "+f.PMID)
	}
	if f.DOI != "" {
		ids = append(ids, "DOI "+f.DOI)
	}
	line := fmt.Sprintf("[%d] %s. %s. %s %s", n, strings.TrimSuffix(f.Title, "."), f.Authors, f.Container, year)
	return strings.TrimSpace(line) + " (" + strings.Join(ids, ", ") + ")", nil
}

func (m module) save() *tool.Tool {
	return &tool.Tool{
		Name:  "save_references",
		Areas: tool.Areas{tool.AreaFiles: tool.Never},
		Title: "Save to References",
		Kind:  tool.Action,
		Description: "Save papers to the person's References by their DOIs, PMIDs, PMCIDs or arXiv numbers (from a search). " +
			"library: a team's library by name; their own when left out. collection: name or path, optional. Papers already there are not added twice.",
		Params: `{"type":"object","properties":{"ids":{"type":"array","items":{"type":"string"},"maxItems":` + strconv.Itoa(maxRecords) + `},"library":{"type":"string"},` +
			`"collection":{"type":"string"}},"required":["ids"]}`,
		Access: refsAccess("edit right in the library chosen"),
		Needs:  func() bool { return m.References != nil && m.pubmed() },
		// arXiv papers are looked up one by one at its pace.
		Timeout: 2 * time.Minute, MaxResult: 3000,
		Label: func(a tool.Args) string { return "Saving " + tool.Count(len(a.Strs("ids")), "paper") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			to, known, arxiv, err := m.saving(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			lines := append(slices.Clone(known), arxiv...)
			fields := []tool.ActionField{{Label: "Library", Value: to.shelf.lib.Name}}
			if to.coll.ID != 0 {
				fields = append(fields, tool.ActionField{Label: "Collection", Value: to.Path()})
			}
			return tool.Proposal{Summary: "Save " + tool.Count(len(lines), "paper") + " to " + to.name(),
				Fields: append(fields, tool.ActionField{Label: tool.Count(len(lines), "paper"), Value: strings.Join(lines, "\n")})}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			to, known, arxiv, err := m.saving(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			a := actor(c.Person)
			g, err := m.References.Authorize(ctx, a, references.Target{Kind: references.OnLibrary, ID: to.shelf.lib.ID}, references.NeedEdit)
			if err != nil {
				return tool.Result{}, err
			}
			added, dup := 0, 0
			var problems []string
			if len(known) > 0 {
				res, err := m.References.ImportIDs(ctx, a, g, strings.Join(known, "\n"), to.coll.ID)
				if err != nil {
					return tool.Result{}, refuse(err)
				}
				added, dup, problems = res.Added, res.Duplicates, res.Problems
			}
			for _, id := range arxiv {
				p, err := m.Preprints.ArxivPaper(ctx, id)
				if err != nil {
					problems = append(problems, "arXiv "+id+": "+err.Error())
					continue
				}
				rec, err := m.References.Create(ctx, a, g, references.NewRecord{CSL: p.CSL(), Collection: to.coll.ID})
				if err != nil {
					msg, ok := tool.Refusal(err)
					if !ok {
						return tool.Result{}, err
					}
					problems = append(problems, "arXiv "+id+": "+msg)
					continue
				}
				if rec.Existing {
					dup++
				} else {
					added++
				}
			}
			text := fmt.Sprintf("Done: %d added to %s, %d already there.", added, to.name(), dup)
			if to.coll.ID != 0 && dup > 0 {
				text = fmt.Sprintf("Done: %d added to %s, %d already in the library (now in %s too).", added, to.name(), dup, to.coll.Name)
			}
			if len(problems) > 0 {
				text += "\nNot added: " + strings.Join(problems, "; ")
			}
			link := "/references"
			if to.coll.ID != 0 {
				link = to.link()
			}
			return tool.Result{Text: text, Note: fmt.Sprintf("%d added", added), Link: link}, nil
		},
	}
}

// saving are where a save goes (a library where the person may add, or
// a collection of one, named by "collection") and its identifiers: those
// PubMed and Crossref know (DOI, PMID, PMCID) and arXiv numbers, each
// once.
func (m module) saving(ctx context.Context, c *tool.Call) (place, []string, []string, error) {
	to, err := m.saveTo(ctx, c)
	if err != nil {
		return to, nil, nil, err
	}
	var known, arxiv []string
	for _, id := range c.Args.Strs("ids") {
		if ax, ok := preprints.ArxivID(id); ok && m.open() {
			if !slices.Contains(arxiv, ax) {
				arxiv = append(arxiv, ax)
			}
			continue
		}
		if _, ok := oneID(id); !ok {
			return to, nil, nil, tool.Refuse(strconv.Quote(id) + " is not a DOI, PMID, PMCID or arXiv number")
		}
		if !slices.Contains(known, id) {
			known = append(known, id)
		}
	}
	if len(known)+len(arxiv) == 0 {
		return to, nil, nil, tool.Refuse("ids names no paper")
	}
	if len(known)+len(arxiv) > maxRecords {
		return to, nil, nil, tool.Refuse(fmt.Sprintf("at most %d papers at once", maxRecords))
	}
	return to, known, arxiv, nil
}

// saveTo is the collection a save names (edit right there), or else the
// library: the one named, or the person's own.
func (m module) saveTo(ctx context.Context, c *tool.Call) (place, error) {
	if c.Args.Str("collection") != "" {
		p, _, err := m.collection(ctx, c, references.NeedEdit)
		return p, err
	}
	libs, err := m.References.Libraries(ctx, actor(c.Person))
	if err != nil {
		return place{}, err
	}
	var lib references.Library
	if want := c.Args.Str("library"); want != "" {
		i := slices.IndexFunc(libs, func(l references.Library) bool { return strings.EqualFold(l.Name, want) })
		if i < 0 {
			return place{}, tool.Refuse("no library called " + strconv.Quote(want))
		}
		lib = libs[i]
	} else if len(libs) > 0 {
		lib = libs[0]
	}
	if lib.ID == 0 || lib.Can == "read" {
		return place{}, tool.Refuse("you may not add papers to " + lib.Name)
	}
	return place{shelf: &shelf{lib: lib}}, nil
}

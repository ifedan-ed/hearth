package ncbi

import (
	"bytes"
	"context"
	"encoding/xml"
	"net/url"
	"strconv"
	"strings"

	"hearth/internal/csl"
)

// Record is one PubMed paper in full: its citation as CSL-JSON (authors
// with given names, the journal's full and short titles, the date, volume,
// issue, pages, identifiers, the abstract) and what PubMed adds for
// finding it again (MeSH headings, keywords, publication types).
type Record struct {
	PMID     string   `json:"pmid"`
	PMCID    string   `json:"pmcid,omitempty"`
	DOI      string   `json:"doi,omitempty"`
	CSL      csl.Item `json:"csl"`
	Abstract string   `json:"abstract,omitempty"`
	MeSH     []string `json:"mesh,omitempty"`
	Keywords []string `json:"keywords,omitempty"`
	PubTypes []string `json:"pubTypes,omitempty"`
}

// Records reads the papers' full records with efetch, in the order of
// pmids (unknown ones left out), up to 200 a request.
func (c *Client) Records(ctx context.Context, pmids []string) ([]Record, error) {
	pmids = cleanPMIDs(pmids)
	var out []Record
	for start := 0; start < len(pmids); start += 200 {
		chunk := pmids[start:min(start+200, len(pmids))]
		v := url.Values{"db": {"pubmed"}, "id": {strings.Join(chunk, ",")}, "retmode": {"xml"}}
		// Read the XML once, before a broken HTTP 200 response could
		// keep all retries for this selection failing for a week.
		var recs []Record
		k := c.eutils("PubMed", "efetch", v, recordFor)
		k.decode = func(body []byte) error {
			var err error
			recs, err = parsePubMedXML(body, true)
			return err
		}
		if _, err := c.get(ctx, k); err != nil {
			return nil, err
		}
		byID := map[string]Record{}
		for _, r := range recs {
			byID[r.PMID] = r
		}
		for _, id := range chunk {
			if r, ok := byID[id]; ok {
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// Record reads one paper; ErrNotFound when PubMed has no such PMID.
func (c *Client) Record(ctx context.Context, pmid string) (Record, error) {
	rs, err := c.Records(ctx, []string{pmid})
	if err != nil {
		return Record{}, err
	}
	if len(rs) == 0 {
		return Record{}, ErrNotFound
	}
	return rs[0], nil
}

// text is an element's whole text, inline markup (<i>, <sup>, <b>)
// included as plain text, spaces gathered.
type text string

func (t *text) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	var b strings.Builder
	depth := 0
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch x := tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			if depth == 0 {
				*t = text(strings.Join(strings.Fields(b.String()), " "))
				return nil
			}
			depth--
		case xml.CharData:
			b.Write(x)
		}
	}
}

// pmAbstract is one part of an abstract: its label (BACKGROUND,
// METHODS) and its text.
type pmAbstract struct {
	Label string
	Text  text
}

func (a *pmAbstract) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	for _, at := range start.Attr {
		if at.Name.Local == "Label" {
			a.Label = at.Value
		}
	}
	return a.Text.UnmarshalXML(d, start)
}

type pmArticleSet struct {
	XMLName  xml.Name
	Errors   []struct{}  `xml:"ERROR"`
	Articles []pmArticle `xml:"PubmedArticle"`
	Books    []pmBook    `xml:"PubmedBookArticle"`
}

type pmAuthor struct {
	LastName       text   `xml:"LastName"`
	ForeName       text   `xml:"ForeName"`
	Initials       text   `xml:"Initials"`
	Suffix         text   `xml:"Suffix"`
	CollectiveName text   `xml:"CollectiveName"`
	ValidYN        string `xml:"ValidYN,attr"`
}

type pmDate struct {
	Year        string `xml:"Year"`
	Month       string `xml:"Month"`
	Day         string `xml:"Day"`
	MedlineDate string `xml:"MedlineDate"`
}

type pmArticle struct {
	Citation struct {
		PMID    string `xml:"PMID"`
		Article struct {
			Journal struct {
				ISSN  []string `xml:"ISSN"`
				Issue struct {
					Volume  string `xml:"Volume"`
					Issue   string `xml:"Issue"`
					PubDate pmDate `xml:"PubDate"`
				} `xml:"JournalIssue"`
				Title  text `xml:"Title"`
				Abbrev text `xml:"ISOAbbreviation"`
			} `xml:"Journal"`
			Title      text `xml:"ArticleTitle"`
			VernTitle  text `xml:"VernacularTitle"`
			Pagination struct {
				MedlinePgn string `xml:"MedlinePgn"`
			} `xml:"Pagination"`
			ELocations []struct {
				Type  string `xml:"EIdType,attr"`
				Value string `xml:",chardata"`
			} `xml:"ELocationID"`
			Abstract  []pmAbstract `xml:"Abstract>AbstractText"`
			Authors   []pmAuthor   `xml:"AuthorList>Author"`
			Language  []string     `xml:"Language"`
			PubTypes  []text       `xml:"PublicationTypeList>PublicationType"`
			ArticleDt []pmDate     `xml:"ArticleDate"`
		} `xml:"Article"`
		JournalInfo struct {
			TA string `xml:"MedlineTA"`
		} `xml:"MedlineJournalInfo"`
		MeSH     []text `xml:"MeshHeadingList>MeshHeading>DescriptorName"`
		Keywords []text `xml:"KeywordList>Keyword"`
	} `xml:"MedlineCitation"`
	Data struct {
		IDs []struct {
			Type  string `xml:"IdType,attr"`
			Value string `xml:",chardata"`
		} `xml:"ArticleIdList>ArticleId"`
	} `xml:"PubmedData"`
}

type pmBook struct {
	Doc struct {
		PMID string `xml:"PMID"`
		Book struct {
			Publisher struct {
				Name     text `xml:"PublisherName"`
				Location text `xml:"PublisherLocation"`
			} `xml:"Publisher"`
			Title   text       `xml:"BookTitle"`
			PubDate pmDate     `xml:"PubDate"`
			Authors []pmAuthor `xml:"AuthorList>Author"`
		} `xml:"Book"`
		Title    text         `xml:"ArticleTitle"`
		Abstract []pmAbstract `xml:"Abstract>AbstractText"`
		Authors  []pmAuthor   `xml:"AuthorList>Author"`
	} `xml:"BookDocument"`
	Data struct {
		IDs []struct {
			Type  string `xml:"IdType,attr"`
			Value string `xml:",chardata"`
		} `xml:"ArticleIdList>ArticleId"`
	} `xml:"PubmedBookData"`
}

// ParsePubMedXML reads efetch's PubMed XML (PubmedArticleSet), journal
// articles and book chapters alike. It is exported for the library's
// import of PubMed XML files saved from PubMed's own site.
func ParsePubMedXML(body []byte) ([]Record, error) {
	return parsePubMedXML(body, false)
}

func parsePubMedXML(body []byte, efetch bool) ([]Record, error) {
	var set pmArticleSet
	d := xml.NewDecoder(bytes.NewReader(body))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	if err := d.Decode(&set); err != nil || efetch && (set.XMLName.Local != "PubmedArticleSet" || len(set.Errors) > 0) {
		return nil, &Error{Service: "PubMed", Message: "the records could not be read"}
	}
	out := make([]Record, 0, len(set.Articles)+len(set.Books))
	for _, a := range set.Articles {
		out = append(out, a.record())
	}
	for _, b := range set.Books {
		out = append(out, b.record())
	}
	return out, nil
}

func (a pmArticle) record() Record {
	m, art := a.Citation, a.Citation.Article
	r := Record{PMID: strings.TrimSpace(m.PMID)}
	for _, id := range a.Data.IDs {
		switch id.Type {
		case "doi":
			r.DOI = NormalizeDOI(id.Value)
		case "pmc":
			r.PMCID = strings.TrimSpace(id.Value)
		}
	}
	for _, e := range art.ELocations {
		if e.Type == "doi" && r.DOI == "" {
			r.DOI = NormalizeDOI(e.Value)
		}
	}
	title := string(art.Title)
	if title == "" {
		title = string(art.VernTitle)
	}
	it := csl.Item{
		ID: "pmid:" + r.PMID, Type: "article-journal",
		Title:          strings.TrimSuffix(strings.TrimPrefix(strings.TrimSuffix(title, "]."), "["), "."),
		ContainerTitle: titleCase(string(art.Journal.Title)), ContainerTitleShort: string(art.Journal.Abbrev),
		Volume: art.Journal.Issue.Volume, Issue: art.Journal.Issue.Issue, Page: art.Pagination.MedlinePgn,
		Author: names(art.Authors), Issued: date(art.Journal.Issue.PubDate),
		PMID: r.PMID, PMCID: r.PMCID, DOI: r.DOI,
	}
	if it.ContainerTitleShort == "" {
		it.ContainerTitleShort = m.JournalInfo.TA
	}
	if it.Issued == nil && len(art.ArticleDt) > 0 {
		it.Issued = date(art.ArticleDt[0])
	}
	if len(art.Journal.ISSN) > 0 {
		it.ISSN = strings.TrimSpace(art.Journal.ISSN[0])
	}
	if len(art.Language) > 0 {
		it.Language = art.Language[0]
	}
	r.Abstract = abstract(art.Abstract)
	it.Abstract = r.Abstract
	r.CSL = it
	for _, h := range m.MeSH {
		r.MeSH = append(r.MeSH, string(h))
	}
	for _, k := range m.Keywords {
		r.Keywords = append(r.Keywords, string(k))
	}
	for _, p := range art.PubTypes {
		r.PubTypes = append(r.PubTypes, string(p))
	}
	return r
}

func (b pmBook) record() Record {
	d := b.Doc
	r := Record{PMID: strings.TrimSpace(d.PMID)}
	for _, id := range b.Data.IDs {
		if id.Type == "doi" {
			r.DOI = NormalizeDOI(id.Value)
		}
	}
	it := csl.Item{ID: "pmid:" + r.PMID, Type: "book", Title: strings.TrimSuffix(string(d.Book.Title), "."),
		Publisher: string(d.Book.Publisher.Name), PublisherPlace: string(d.Book.Publisher.Location),
		Issued: date(d.Book.PubDate), Author: names(d.Book.Authors), PMID: r.PMID, DOI: r.DOI}
	if t := string(d.Title); t != "" {
		// A chapter of a book (as the NCBI Bookshelf's): the book is its
		// container.
		it.Type, it.ContainerTitle, it.Title = "chapter", it.Title, strings.TrimSuffix(t, ".")
		if a := names(d.Authors); len(a) > 0 {
			it.Editor, it.Author = it.Author, a
		}
	}
	r.Abstract = abstract(d.Abstract)
	it.Abstract = r.Abstract
	r.CSL = it
	return r
}

func names(as []pmAuthor) []csl.Name {
	var out []csl.Name
	for _, a := range as {
		if a.ValidYN == "N" {
			continue
		}
		if a.CollectiveName != "" {
			out = append(out, csl.Name{Literal: string(a.CollectiveName)})
			continue
		}
		given := string(a.ForeName)
		if given == "" {
			given = string(a.Initials)
		}
		out = append(out, csl.Name{Family: string(a.LastName), Given: given, Suffix: string(a.Suffix)})
	}
	return out
}

func abstract(parts []pmAbstract) string {
	var paras []string
	for _, p := range parts {
		t := string(p.Text)
		if p.Label != "" && !strings.EqualFold(p.Label, "UNLABELLED") {
			t = p.Label + ": " + t
		}
		if t != "" {
			paras = append(paras, t)
		}
	}
	return strings.Join(paras, "\n")
}

var months = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}

// date reads PubMed's PubDate: Year, Month (a name or a number), Day, or
// a MedlineDate text such as "2019 Jan-Feb" or "1998 Spring".
func date(p pmDate) *csl.Date {
	y, _ := strconv.Atoi(strings.TrimSpace(p.Year))
	if y == 0 {
		if s := strings.TrimSpace(p.MedlineDate); s != "" {
			if y = leadingYear(s); y > 0 {
				d := csl.NewDate(y, 0, 0)
				if f := strings.Fields(s); len(f) > 1 {
					if mo, ok := months[strings.ToLower(f[1][:min(3, len(f[1]))])]; ok {
						d = csl.NewDate(y, mo, 0)
					}
				}
				return d
			}
			return &csl.Date{Raw: s}
		}
		return nil
	}
	mo, _ := strconv.Atoi(p.Month)
	if mo == 0 && len(p.Month) >= 3 {
		mo = months[strings.ToLower(p.Month[:3])]
	}
	day, _ := strconv.Atoi(p.Day)
	return csl.NewDate(y, mo, day)
}

// titleCase turns PubMed's lower-case journal titles ("The Cochrane
// database of systematic reviews") into the way journals write their
// names, leaving short joining words small; CSL styles that want the
// abbreviation use container-title-short instead.
func titleCase(s string) string {
	small := map[string]bool{"of": true, "and": true, "the": true, "in": true, "for": true, "on": true, "a": true, "an": true, "de": true, "la": true, "und": true, "der": true, "&": true, "to": true}
	words := strings.Fields(s)
	for i, w := range words {
		lw := strings.ToLower(w)
		if i > 0 && small[lw] || strings.ToUpper(w) == w && len(w) > 1 {
			continue
		}
		r := []rune(w)
		if len(r) > 0 && r[0] >= 'a' && r[0] <= 'z' {
			r[0] -= 'a' - 'A'
		}
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

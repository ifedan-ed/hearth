package ncbi

import (
	"bytes"
	"context"
	"encoding/xml"
	"net/url"
	"strings"
)

// FullText is an open-access paper's text from PMC, in sections. Tables,
// figures and the reference list are left out: what it is for is reading
// and quoting the argument (the Copilot, smart citations), and its
// figures are better seen in the paper itself.
type FullText struct {
	PMCID string `json:"pmcid"`
	PMID  string `json:"pmid,omitempty"`
	DOI   string `json:"doi,omitempty"`
	Title string `json:"title"`
	// License is the article's licence address or text ("" when none is
	// given), so a reader knows what may be quoted.
	License  string    `json:"license,omitempty"`
	Abstract string    `json:"abstract,omitempty"`
	Sections []Section `json:"sections"`
}

// Section is one heading and its paragraphs (sub-sections come after
// their parent, their heading joined to it with " / ").
type Section struct {
	Heading    string   `json:"heading"`
	Paragraphs []string `json:"paragraphs"`
}

// Text is the whole text as plain paragraphs with headings.
func (f FullText) Text() string {
	var b strings.Builder
	b.WriteString(f.Title)
	if f.Abstract != "" {
		b.WriteString("\n\nAbstract\n" + f.Abstract)
	}
	for _, s := range f.Sections {
		if s.Heading != "" {
			b.WriteString("\n\n" + s.Heading)
		}
		for _, p := range s.Paragraphs {
			b.WriteString("\n" + p)
		}
	}
	return b.String()
}

// FullText reads an open-access paper from PMC with efetch (db=pmc, JATS
// XML). NCBI retired its separate OA web service in August 2026; efetch
// gives the same text for the open-access subset. A paper whose publisher
// does not allow it comes back without a body: ErrNotOpen.
func (c *Client) FullText(ctx context.Context, pmcid string) (FullText, error) {
	id, ok := ParsePMCID(pmcid)
	if !ok {
		return FullText{}, ErrNotFound
	}
	v := url.Values{"db": {"pmc"}, "id": {strings.TrimPrefix(id, "PMC")}}
	body, err := c.get(ctx, c.eutils("PMC", "efetch", v, recordFor))
	if err != nil {
		return FullText{}, err
	}
	return ParseJATS(body)
}

// jats is the part of a JATS article read here.
type jats struct {
	Front struct {
		Meta struct {
			IDs []struct {
				Type  string `xml:"pub-id-type,attr"`
				Value string `xml:",chardata"`
			} `xml:"article-id"`
			Title    text   `xml:"title-group>article-title"`
			Abstract []jsec `xml:"abstract"`
			License  []struct {
				Href string `xml:"href,attr"`
				Text text   `xml:"license-p"`
			} `xml:"permissions>license"`
		} `xml:"article-meta"`
	} `xml:"front"`
	Body *struct {
		Paras    []text `xml:"p"`
		Sections []jsec `xml:"sec"`
	} `xml:"body"`
}

// jsec is a JATS section: its title, paragraphs and sub-sections.
type jsec struct {
	Title    text   `xml:"title"`
	Paras    []text `xml:"p"`
	Sections []jsec `xml:"sec"`
}

func (s jsec) flatten(prefix string, out *[]Section) {
	head := string(s.Title)
	if prefix != "" && head != "" {
		head = prefix + " / " + head
	} else if head == "" {
		head = prefix
	}
	sec := Section{Heading: head}
	for _, p := range s.Paras {
		if p != "" {
			sec.Paragraphs = append(sec.Paragraphs, string(p))
		}
	}
	if len(sec.Paragraphs) > 0 {
		*out = append(*out, sec)
	}
	for _, sub := range s.Sections {
		sub.flatten(head, out)
	}
}

// ParseJATS reads a PMC article set's first article.
func ParseJATS(body []byte) (FullText, error) {
	var set struct {
		Articles []jats `xml:"article"`
	}
	d := xml.NewDecoder(bytes.NewReader(body))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	if err := d.Decode(&set); err != nil {
		return FullText{}, &Error{Service: "PMC", Message: "the article could not be read"}
	}
	if len(set.Articles) == 0 {
		return FullText{}, ErrNotFound
	}
	a := set.Articles[0]
	if a.Body == nil {
		return FullText{}, ErrNotOpen
	}
	f := FullText{Title: string(a.Front.Meta.Title)}
	for _, id := range a.Front.Meta.IDs {
		v := strings.TrimSpace(id.Value)
		switch id.Type {
		case "pmcid":
			f.PMCID = v
		case "pmcaid":
			if f.PMCID == "" {
				f.PMCID = "PMC" + v
			}
		case "pmid":
			f.PMID = v
		case "doi":
			f.DOI = NormalizeDOI(v)
		}
	}
	if l := a.Front.Meta.License; len(l) > 0 {
		f.License = l[0].Href
		if f.License == "" {
			f.License = string(l[0].Text)
		}
	}
	var abs []Section
	for _, s := range a.Front.Meta.Abstract {
		s.flatten("", &abs)
	}
	var ap []string
	for _, s := range abs {
		p := strings.Join(s.Paragraphs, "\n")
		if s.Heading != "" {
			p = s.Heading + ": " + p
		}
		ap = append(ap, p)
	}
	f.Abstract = strings.Join(ap, "\n")
	if len(a.Body.Paras) > 0 {
		top := Section{}
		for _, p := range a.Body.Paras {
			top.Paragraphs = append(top.Paragraphs, string(p))
		}
		f.Sections = append(f.Sections, top)
	}
	for _, s := range a.Body.Sections {
		s.flatten("", &f.Sections)
	}
	if len(f.Sections) == 0 {
		return FullText{}, ErrNotOpen
	}
	return f, nil
}

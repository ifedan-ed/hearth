package ncbi

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"hearth/internal/csl"
)

// ISBN looks a book up at Open Library by its ISBN (the books API's
// "data" view: title, authors by name, publisher, place and date) and
// gives it as a CSL book. ErrNotFound when Open Library has no edition
// with this ISBN. isbn is digits only (an ISBN-10 may end in X).
func (c *Client) ISBN(ctx context.Context, isbn string) (csl.Item, error) {
	isbn = strings.ToUpper(strings.TrimSpace(isbn))
	if isbn == "" || strings.Trim(isbn, "0123456789X") != "" {
		return csl.Item{}, ErrNotFound
	}
	u := c.cfg.OpenLibraryURL + "/api/books?bibkeys=ISBN:" + isbn + "&format=json&jscmd=data"
	body, err := c.get(ctx, call{service: "Open Library", url: u, limiter: c.olLimit, cacheFor: recordFor})
	if err != nil {
		return csl.Item{}, err
	}
	return OpenLibraryCSL(body, isbn)
}

// openLibraryBook is the parts of the books API's "data" view used here.
type openLibraryBook struct {
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Authors  []struct {
		Name string `json:"name"`
	} `json:"authors"`
	Publishers []struct {
		Name string `json:"name"`
	} `json:"publishers"`
	Places []struct {
		Name string `json:"name"`
	} `json:"publish_places"`
	Date string `json:"publish_date"`
	URL  string `json:"url"`
}

// aYear is the first four-digit year in Open Library's free-text date
// ("2009", "March 3, 2009", "c1998").
var aYear = regexp.MustCompile(`\b(1[5-9]|20)\d\d\b`)

// OpenLibraryCSL reads the books API's answer for one ISBN.
func OpenLibraryCSL(body []byte, isbn string) (csl.Item, error) {
	var all map[string]openLibraryBook
	if err := json.Unmarshal(body, &all); err != nil {
		return csl.Item{}, &Error{Service: "Open Library", Message: "the answer could not be read"}
	}
	b, ok := all["ISBN:"+isbn]
	if !ok || strings.TrimSpace(b.Title) == "" {
		return csl.Item{}, ErrNotFound
	}
	it := csl.Item{Type: "book", Title: strings.TrimSpace(b.Title), ISBN: isbn, URL: strings.Replace(b.URL, "http://", "https://", 1)}
	if s := strings.TrimSpace(b.Subtitle); s != "" {
		it.Title += ": " + s
	}
	for _, a := range b.Authors {
		if n := personName(a.Name); n != (csl.Name{}) {
			it.Author = append(it.Author, n)
		}
	}
	if len(b.Publishers) > 0 {
		it.Publisher = strings.TrimSpace(b.Publishers[0].Name)
	}
	if len(b.Places) > 0 {
		it.PublisherPlace = strings.TrimSpace(b.Places[0].Name)
	}
	if y, err := strconv.Atoi(aYear.FindString(b.Date)); err == nil {
		it.Issued = &csl.Date{DateParts: [][]any{{y}}}
	}
	return it, nil
}

// personName is a name written given names first ("Thomas H. Cormen") as
// CSL's parts: the last word is the family name, or the last two when
// the one before is a particle ("Ludwig van Beethoven"); a suffix
// ("Jr.") stays with the family name's part. One word is kept whole.
func personName(s string) csl.Name {
	fs := strings.Fields(s)
	if len(fs) == 0 {
		return csl.Name{}
	}
	var suffix string
	if l := strings.ToLower(strings.TrimSuffix(fs[len(fs)-1], ".")); len(fs) > 2 && (l == "jr" || l == "sr" || l == "ii" || l == "iii") {
		suffix, fs = fs[len(fs)-1], fs[:len(fs)-1]
	}
	if len(fs) == 1 {
		return csl.Name{Literal: fs[0]}
	}
	cut := len(fs) - 1
	if p := strings.ToLower(fs[cut-1]); cut > 1 && (p == "van" || p == "von" || p == "de" || p == "der" || p == "da" || p == "di" || p == "le" || p == "la") {
		cut--
	}
	return csl.Name{Family: strings.Join(fs[cut:], " "), Given: strings.Join(fs[:cut], " "), Suffix: suffix}
}

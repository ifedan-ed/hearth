package pim

// Contacts as the web app sees them: a plain model read from a vCard, and
// edits written back onto the card's own lines, so whatever a phone or
// another app put there (IMPP, X-properties, Apple's item groups, labels)
// survives an edit in Hearth.

import (
	"encoding/base64"
	"strings"
	"time"
	"unicode"
)

// Typed is a phone, email or web address with its kind.
type Typed struct {
	// Type: home, work, mobile, fax, pager, main, other.
	Type  string `json:"type"`
	Value string `json:"value"`
}

// ContactName is the structured name (N).
type ContactName struct {
	Prefix     string `json:"prefix,omitempty"`
	Given      string `json:"given,omitempty"`
	Additional string `json:"additional,omitempty"`
	Family     string `json:"family,omitempty"`
	Suffix     string `json:"suffix,omitempty"`
}

// ContactAddress is one postal address (ADR).
type ContactAddress struct {
	Type     string `json:"type"`
	POBox    string `json:"poBox,omitempty"`
	Extended string `json:"extended,omitempty"`
	Street   string `json:"street,omitempty"`
	Locality string `json:"locality,omitempty"`
	Region   string `json:"region,omitempty"`
	Postal   string `json:"postalCode,omitempty"`
	Country  string `json:"country,omitempty"`
}

// Contact is one card, in full.
type Contact struct {
	Book       int64       `json:"book" required:"false"`
	URI        string      `json:"uri" required:"false"`
	ETag       string      `json:"etag" required:"false"`
	UID        string      `json:"uid" required:"false"`
	Version    string      `json:"version" required:"false"`
	FN         string      `json:"fn" required:"false"`
	Name       ContactName `json:"name" required:"false"`
	Nickname   string      `json:"nickname,omitempty" required:"false"`
	Org        string      `json:"org,omitempty" required:"false"`
	Department string      `json:"department,omitempty" required:"false"`
	Title      string      `json:"title,omitempty" required:"false"`
	// Birthday: YYYY-MM-DD, or --MM-DD without a year.
	Birthday  string           `json:"birthday,omitempty" required:"false"`
	Note      string           `json:"note,omitempty" required:"false"`
	Phones    []Typed          `json:"phones" required:"false"`
	Emails    []Typed          `json:"emails" required:"false"`
	URLs      []Typed          `json:"urls" required:"false"`
	Addresses []ContactAddress `json:"addresses" required:"false"`
	Groups    []string         `json:"groups" required:"false"`
	HasPhoto  bool             `json:"hasPhoto" required:"false"`
	Updated   *time.Time       `json:"updated,omitempty" required:"false"`
}

// ContactSummary is what a list row needs.
type ContactSummary struct {
	Book     int64    `json:"book"`
	URI      string   `json:"uri"`
	ETag     string   `json:"etag"`
	FN       string   `json:"fn"`
	SortKey  string   `json:"sortKey"`
	Email    string   `json:"email,omitempty"`
	Phone    string   `json:"phone,omitempty"`
	Org      string   `json:"org,omitempty"`
	Groups   []string `json:"groups"`
	HasPhoto bool     `json:"hasPhoto"`
	// Also is what finds the contact besides what its row shows.
	Also string `json:"also,omitempty" doc:"Its nickname and its other addresses and numbers, for a search"`
}

// typeOf reads a line's kind from its TYPE values.
func typeOf(l *vLine) string {
	ts := l.types()
	has := func(x string) bool {
		for _, t := range ts {
			if t == x {
				return true
			}
		}
		return false
	}
	switch {
	case has("cell") || has("mobile") || has("iphone"):
		return "mobile"
	case has("fax"):
		return "fax"
	case has("pager"):
		return "pager"
	case has("work"):
		return "work"
	case has("home"):
		return "home"
	case has("main") || has("pref") && l.Name == "TEL" && len(ts) == 1:
		return "main"
	}
	return "other"
}

// typeValues is how a kind is written, per version (3.0 in capitals, as
// most 3.0 writers do).
func typeValues(kind, prop, version string) []string {
	var v []string
	switch kind {
	case "mobile":
		v = []string{"cell"}
	case "fax":
		v = []string{"fax"}
	case "pager":
		v = []string{"pager"}
	case "work":
		v = []string{"work"}
		if prop == "TEL" {
			v = append(v, "voice")
		}
	case "home":
		v = []string{"home"}
		if prop == "TEL" {
			v = append(v, "voice")
		}
	case "main":
		v = []string{"main"}
	default:
		if prop == "TEL" {
			v = []string{"voice"}
		} else {
			v = nil
		}
	}
	if version != "4.0" {
		for i := range v {
			v[i] = strings.ToUpper(v[i])
		}
	}
	return v
}

// contactOf reads a card into the model.
func contactOf(c *vCardLines) Contact {
	out := Contact{Version: c.version(), UID: strings.TrimSpace(c.value("UID")), FN: c.value("FN"),
		Nickname: c.value("NICKNAME"), Title: c.value("TITLE"), Note: c.value("NOTE"),
		Phones: []Typed{}, Emails: []Typed{}, URLs: []Typed{}, Addresses: []ContactAddress{}, Groups: []string{}}
	if l := c.first("N"); l != nil {
		p := append(splitEsc(l.Value, ';'), "", "", "", "", "")
		out.Name = ContactName{Family: p[0], Given: p[1], Additional: p[2], Prefix: p[3], Suffix: p[4]}
	}
	if l := c.first("ORG"); l != nil {
		p := append(splitEsc(l.Value, ';'), "")
		out.Org, out.Department = p[0], strings.Join(nonEmpty(p[1:]), ", ")
	}
	out.Birthday = birthdayOf(c.first("BDAY"))
	for _, l := range c.get("TEL") {
		out.Phones = append(out.Phones, Typed{Type: typeOf(l), Value: strings.TrimPrefix(unescText(l.Value), "tel:")})
	}
	for _, l := range c.get("EMAIL") {
		out.Emails = append(out.Emails, Typed{Type: typeOf(l), Value: unescText(l.Value)})
	}
	for _, l := range c.get("URL") {
		out.URLs = append(out.URLs, Typed{Type: typeOf(l), Value: unescText(l.Value)})
	}
	for _, l := range c.get("ADR") {
		p := append(splitEsc(l.Value, ';'), "", "", "", "", "", "", "")
		out.Addresses = append(out.Addresses, ContactAddress{Type: typeOf(l), POBox: p[0], Extended: p[1], Street: p[2],
			Locality: p[3], Region: p[4], Postal: p[5], Country: p[6]})
	}
	out.Groups = categoriesOf(c)
	out.HasPhoto = c.first("PHOTO") != nil && len(photoBytes(c)) > 0
	if rev := c.value("REV"); rev != "" {
		for _, f := range []string{"20060102T150405Z", "2006-01-02T15:04:05Z", time.RFC3339} {
			if t, err := time.Parse(f, rev); err == nil {
				out.Updated = &t
				break
			}
		}
	}
	if out.FN == "" {
		out.FN = displayName(out)
	}
	return out
}

// categoriesOf is every group the card is in (CATEGORIES may repeat).
func categoriesOf(c *vCardLines) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, l := range c.get("CATEGORIES") {
		for _, g := range splitEsc(l.Value, ',') {
			g = strings.TrimSpace(g)
			if g != "" && !seen[strings.ToLower(g)] {
				seen[strings.ToLower(g)] = true
				out = append(out, g)
			}
		}
	}
	return out
}

// birthdayOf reads BDAY in either version's form.
func birthdayOf(l *vLine) string {
	if l == nil {
		return ""
	}
	v := strings.TrimSpace(unescText(l.Value))
	if i := strings.IndexByte(v, 'T'); i > 0 {
		v = v[:i]
	}
	// An iPhone writes a birthday without a year as one in 1604, and says so.
	if y := l.param("X-APPLE-OMIT-YEAR"); len(y) == 4 && strings.HasPrefix(v, y) {
		v = "--" + strings.TrimPrefix(v[4:], "-")
	}
	switch {
	case len(v) == 8 && allDigits(v): // 19900615
		return v[:4] + "-" + v[4:6] + "-" + v[6:]
	case len(v) == 10 && v[4] == '-' && v[7] == '-': // 1990-06-15
		return v
	case len(v) == 6 && strings.HasPrefix(v, "--"): // --0615
		return "--" + v[2:4] + "-" + v[4:]
	case len(v) == 7 && strings.HasPrefix(v, "--"): // --06-15
		return v
	}
	return ""
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// displayName is a name to show when FN is empty.
func displayName(c Contact) string {
	n := strings.Join(nonEmpty([]string{c.Name.Prefix, c.Name.Given, c.Name.Additional, c.Name.Family, c.Name.Suffix}), " ")
	switch {
	case n != "":
		return n
	case c.Org != "":
		return c.Org
	case len(c.Emails) > 0:
		return c.Emails[0].Value
	case len(c.Phones) > 0:
		return c.Phones[0].Value
	}
	return "No name"
}

// summaryOf is a list row.
func summaryOf(c *vCardLines) ContactSummary {
	full := contactOf(c)
	s := ContactSummary{FN: full.FN, Org: full.Org, Groups: full.Groups, HasPhoto: full.HasPhoto, SortKey: sortKey(full)}
	if len(full.Emails) > 0 {
		s.Email = full.Emails[0].Value
	}
	if len(full.Phones) > 0 {
		s.Phone = full.Phones[0].Value
	}
	also := []string{full.Nickname}
	for i, e := range full.Emails {
		if i > 0 {
			also = append(also, e.Value)
		}
	}
	for i, p := range full.Phones {
		if i > 0 {
			also = append(also, p.Value, digits(p.Value))
		}
	}
	s.Also = strings.Join(nonEmpty(also), " ")
	return s
}

// sortKey orders contacts by given name then family name, as phones do,
// without accents or case mattering.
func sortKey(c Contact) string {
	k := strings.TrimSpace(c.Name.Given + " " + c.Name.Family)
	if k == "" {
		k = c.FN
	}
	return foldKey(k)
}

// foldKey lowers a string and drops accents and anything not a letter or
// digit (for sorting and comparing names).
func foldKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		r = unaccent(r)
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' {
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// unaccent maps the common Latin letters with marks to their base letter.
func unaccent(r rune) rune {
	const from = "àáâãäåāăąçćčďèéêëēėęěìíîïīįłñńňòóôõöøōőùúûüūůűųýÿźżž"
	const to = "aaaaaaaaacccdeeeeeeeeiiiiiilnnnoooooooouuuuuuuuyyzzz"
	if i := strings.IndexRune(from, r); i >= 0 {
		return []rune(to)[len([]rune(from[:i]))]
	}
	if r == 'ß' {
		return 's'
	}
	return r
}

// applyContact writes a model's fields onto a card. Lines of properties
// the model does not cover are left as they are; a phone, email, address
// or web address whose value did not change keeps its line (parameters,
// group, label), with only its kind updated.
func applyContact(c *vCardLines, m Contact) {
	version := c.version()
	if version == "" {
		version = "4.0"
		c.set("VERSION", []vLine{{Name: "VERSION", Value: "4.0"}})
	}
	if strings.TrimSpace(m.FN) == "" {
		m.FN = displayName(m)
	}
	c.setText("FN", m.FN)
	n := []string{m.Name.Family, m.Name.Given, m.Name.Additional, m.Name.Prefix, m.Name.Suffix}
	if strings.Join(n, "") == "" {
		// N is required in 3.0; an empty one is allowed.
		if version == "3.0" {
			c.set("N", []vLine{{Name: "N", Value: ";;;;"}})
		} else {
			c.set("N", nil)
		}
	} else {
		keepSet(c, "N", []string{joinEsc(n, ";")})
	}
	// Nicknames are a list, its commas not escaped (RFC 6350 6.2.3).
	c.setField("NICKNAME", m.Nickname, strings.ReplaceAll(escText(m.Nickname), `\,`, ","))
	if was := contactOf(c); was.Org == m.Org && was.Department == m.Department {
		// As it was: units the form shows on one line stay apart.
	} else if m.Org == "" && m.Department == "" {
		c.set("ORG", nil)
	} else {
		parts := []string{m.Org}
		if m.Department != "" {
			parts = append(parts, m.Department)
		}
		keepSet(c, "ORG", []string{joinEsc(parts, ";")})
	}
	c.setText("TITLE", m.Title)
	c.setText("NOTE", m.Note)
	setBirthday(c, m.Birthday, version)
	setTyped(c, "TEL", m.Phones, version, func(v string) string { return digits(v) })
	setTyped(c, "EMAIL", m.Emails, version, strings.ToLower)
	setTyped(c, "URL", m.URLs, version, func(v string) string { return v })
	var adr []Typed
	for _, a := range m.Addresses {
		adr = append(adr, Typed{Type: a.Type, Value: joinEsc([]string{a.POBox, a.Extended, a.Street, a.Locality, a.Region, a.Postal, a.Country}, ";")})
	}
	setTypedRaw(c, "ADR", adr, version)
	setCategories(c, m.Groups)
	c.set("REV", []vLine{{Name: "REV", Value: time.Now().UTC().Format("20060102T150405Z")}})
}

// keepSet sets raw values for a property, keeping the old line (and its
// parameters) when its value is unchanged.
func keepSet(c *vCardLines, name string, raw []string) {
	old := c.get(name)
	var lines []vLine
	for i, v := range raw {
		if i < len(old) {
			l := *old[i]
			l.Value = v
			lines = append(lines, l)
			continue
		}
		lines = append(lines, vLine{Name: name, Value: v})
	}
	c.set(name, lines)
}

// setTyped replaces a multi-valued text property.
func setTyped(c *vCardLines, name string, vals []Typed, version string, norm func(string) string) {
	raw := make([]Typed, 0, len(vals))
	for _, v := range vals {
		v.Value = strings.TrimSpace(v.Value)
		if v.Value == "" {
			continue
		}
		raw = append(raw, Typed{Type: v.Type, Value: escText(v.Value)})
	}
	setTypedRawNorm(c, name, raw, version, func(rawv string) string { return norm(unescText(rawv)) })
}

func setTypedRaw(c *vCardLines, name string, vals []Typed, version string) {
	var kept []Typed
	for _, v := range vals {
		if strings.Trim(v.Value, ";") != "" {
			kept = append(kept, v)
		}
	}
	setTypedRawNorm(c, name, kept, version, func(s string) string { return s })
}

func setTypedRawNorm(c *vCardLines, name string, vals []Typed, version string, norm func(string) string) {
	old := c.get(name)
	used := make([]bool, len(old))
	var lines []vLine
	for _, v := range vals {
		var l vLine
		found := false
		for i, o := range old {
			if !used[i] && norm(o.Value) == norm(v.Value) {
				l, used[i], found = *o, true, true
				break
			}
		}
		if !found {
			l = vLine{Name: name}
		}
		l.Value = v.Value
		if !found || typeOf(&l) != v.Type {
			// Keep PREF and other parameters; replace only the kind.
			tv := typeValues(v.Type, name, version)
			if hasPref(&l) && version != "4.0" {
				tv = append(tv, "PREF")
			}
			l.setParam("TYPE", tv...)
		}
		lines = append(lines, l)
	}
	c.set(name, lines)
}

func hasPref(l *vLine) bool {
	for _, t := range l.types() {
		if t == "pref" {
			return true
		}
	}
	return false
}

// setBirthday writes BDAY as the card's version spells it.
func setBirthday(c *vCardLines, b, version string) {
	b = strings.TrimSpace(b)
	if b == birthdayOf(c.first("BDAY")) {
		return // as it was, also one the form cannot show
	}
	if b == "" {
		c.set("BDAY", nil)
		return
	}
	v := b
	if version == "4.0" {
		v = strings.ReplaceAll(b, "-", "")
		if strings.HasPrefix(b, "--") {
			v = "--" + strings.ReplaceAll(b[2:], "-", "")
		}
	}
	keepSet(c, "BDAY", []string{v})
	if l := c.first("BDAY"); l != nil {
		l.setParam("VALUE")
		l.setParam("X-APPLE-OMIT-YEAR")
		if version == "4.0" {
			l.setParam("VALUE", "date")
		}
	}
}

// setCategories writes the groups on one CATEGORIES line.
func setCategories(c *vCardLines, groups []string) {
	seen := map[string]bool{}
	var keep []string
	for _, g := range groups {
		g = strings.TrimSpace(g)
		if g != "" && !seen[strings.ToLower(g)] {
			seen[strings.ToLower(g)] = true
			keep = append(keep, g)
		}
	}
	if len(keep) == 0 {
		c.set("CATEGORIES", nil)
		return
	}
	c.set("CATEGORIES", []vLine{{Name: "CATEGORIES", Value: joinEsc(keep, ",")}})
}

// photoBytes is the card's photo, decoded (nil when it has none, or only
// a link to one elsewhere, which Hearth does not fetch).
func photoBytes(c *vCardLines) []byte {
	l := c.first("PHOTO")
	if l == nil {
		return nil
	}
	v := strings.TrimSpace(l.Value)
	if strings.HasPrefix(v, "data:") {
		_, payload, ok := strings.Cut(v, ",")
		if !ok || !strings.Contains(v[:strings.IndexByte(v, ',')], ";base64") {
			return nil
		}
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
		if err != nil {
			return nil
		}
		return b
	}
	enc := strings.ToLower(l.param("ENCODING"))
	if enc == "b" || enc == "base64" {
		b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(v), ""))
		if err != nil {
			return nil
		}
		return b
	}
	return nil
}

// setPhoto puts a JPEG on the card as its version spells it (nil removes
// the photo).
func setPhoto(c *vCardLines, jpeg []byte) {
	if jpeg == nil {
		c.set("PHOTO", nil)
		return
	}
	b64 := base64.StdEncoding.EncodeToString(jpeg)
	if c.version() == "4.0" {
		c.set("PHOTO", []vLine{{Name: "PHOTO", Value: "data:image/jpeg;base64," + b64}})
		return
	}
	c.set("PHOTO", []vLine{{Name: "PHOTO", Params: []vParam{{Name: "ENCODING", Values: []string{"b"}}, {Name: "TYPE", Values: []string{"JPEG"}}}, Value: b64}})
}

// newCardLines is an empty 4.0 card with a UID.
func newCardLines(uid string) *vCardLines {
	return &vCardLines{Lines: []vLine{
		{Name: "VERSION", Value: "4.0"},
		{Name: "UID", Value: uid},
		{Name: "PRODID", Value: "-//Hearth//Contacts//EN"},
	}}
}

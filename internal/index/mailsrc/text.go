package mailsrc

// Turning a mail into the text the index holds.
//
// What goes into the text decides what a search finds, so this is where
// quality is won: quoted replies are dropped (otherwise every reply in a
// thread matches the first message), whitespace is collapsed, and the
// subject and correspondents head the text. The index cuts long texts
// into parts itself and heads every part with the document's title (the
// subject), so a part from the middle of a long mail still knows what
// the mail is about.

import (
	"html"
	"regexp"
	"strings"
)

// textAddress is a mail address with an optional display name.
type textAddress struct {
	Name  string
	Email string
}

func (a textAddress) String() string {
	if a.Name == "" {
		return a.Email
	}
	return a.Name + " <" + a.Email + ">"
}

// mailText is the subset of a JMAP Email that is embedded.
type mailText struct {
	Subject    string
	From       []textAddress
	To         []textAddress
	Cc         []textAddress
	Body       string // plain text, or HTML when BodyIsHTML
	BodyIsHTML bool
	// Files are the names of the files the mail carries.
	Files []string
}

// header is the subject, the correspondents and the files' names, as
// lines.
func header(m mailText) string {
	var b strings.Builder
	b.WriteString("Subject: " + oneLine(m.Subject) + "\n")
	if len(m.From) > 0 {
		b.WriteString("From: " + joinAddrs(m.From) + "\n")
	}
	if len(m.To) > 0 {
		b.WriteString("To: " + joinAddrs(m.To) + "\n")
	}
	if len(m.Cc) > 0 {
		b.WriteString("Cc: " + joinAddrs(m.Cc) + "\n")
	}
	if len(m.Files) > 0 {
		b.WriteString("Attachments: " + oneLine(strings.Join(m.Files, ", ")) + "\n")
	}
	return b.String() + "\n"
}

// text is a mail as the index holds it: the subject and correspondents,
// then the body without what it quotes. Empty when the mail has no
// subject, no body and no files (nothing to find it by).
func text(m mailText) string {
	body := m.Body
	if m.BodyIsHTML {
		body = htmlToText(body)
	}
	body = clean(stripQuoted(body))
	if body == "" && strings.TrimSpace(m.Subject) == "" && len(m.Files) == 0 {
		return ""
	}
	// Postgres takes no NUL in a text.
	return strings.ReplaceAll(strings.TrimRight(header(m)+body, "\n"), "\x00", "")
}

// replyIntro matches the line mail clients put above a quoted original,
// in the languages seen most often. Everything from there on is the old
// message and is dropped.
var replyIntro = regexp.MustCompile(`(?i)^\s*(on\s.{1,200}\swrote:|am\s.{1,200}\sschrieb.{0,40}:|le\s.{1,200}\sa\s[ée]crit\s?:|el\s.{1,200}\sescribi[oó]:|-{2,}\s*original message\s*-{2,}|-{2,}\s*forwarded message\s*-{2,}|_{5,})\s*$`)

// stripQuoted removes ">" quoted lines and cuts at a reply introduction.
// A forwarded message is cut too: its text belongs to the original sender
// and would otherwise dominate the forward's vector.
func stripQuoted(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	kept := lines[:0]
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if replyIntro.MatchString(trimmed) {
			break
		}
		if strings.HasPrefix(trimmed, ">") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

var (
	spaces     = regexp.MustCompile(`[ \t\f\v\x{00a0}]+`)
	blankLines = regexp.MustCompile(`\n\s*\n+`)
)

// clean collapses runs of spaces, keeps paragraph breaks as one blank line
// and trims every line.
func clean(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = spaces.ReplaceAllString(text, " ")
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	text = strings.Join(lines, "\n")
	text = blankLines.ReplaceAllString(text, "\n\n")
	return strings.TrimSpace(text)
}

var (
	dropBlocks = regexp.MustCompile(`(?is)<(script|style|head|title)\b.*?</(script|style|head|title)\s*>`)
	blockTags  = regexp.MustCompile(`(?i)<\s*(br|/p|/div|/tr|/li|/h[1-6]|/table|/blockquote)\b[^>]*>`)
	quoteBlock = regexp.MustCompile(`(?is)<blockquote\b.*?</blockquote\s*>`)
	anyTag     = regexp.MustCompile(`(?s)<[^>]*>`)
	comments   = regexp.MustCompile(`(?s)<!--.*?-->`)
)

// htmlToText is a deliberately small HTML-to-text conversion: enough to get
// the words of an HTML-only mail. Quoted blocks are dropped
// for the same reason as ">" lines in plain text.
func htmlToText(s string) string {
	s = comments.ReplaceAllString(s, " ")
	s = dropBlocks.ReplaceAllString(s, " ")
	s = quoteBlock.ReplaceAllString(s, "\n")
	s = blockTags.ReplaceAllString(s, "\n")
	s = anyTag.ReplaceAllString(s, " ")
	return html.UnescapeString(s)
}

func joinAddrs(as []textAddress) string {
	parts := make([]string, 0, len(as))
	for _, a := range as {
		parts = append(parts, a.String())
	}
	return strings.Join(parts, ", ")
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\x00", "")), " ")
}

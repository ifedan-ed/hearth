package mail

// Letter is the one design every mail Hearth writes itself shares:
// Hearth's mark at the top, one short heading, one line under it, the
// one thing the mail is for shown large (a code in big spaced digits, or
// one button), any facts as quiet rows, and a footer that says why the
// mail came. It is written twice, as HTML built for mail clients and as
// plain text with the same words.
//
// The HTML follows what mail clients can draw: tables for layout, inline
// styles, system fonts, at most 560 px wide (Outlook's Word engine is
// held there by a conditional table), a button Outlook draws as a filled
// cell, a dark palette for clients that honour prefers-color-scheme, and
// nothing loaded from elsewhere: the mark is a small PNG inside the mail
// (Content-ID), never a remote image.
//
// Codes are one run of digits in one text node, spaced by CSS only, so a
// copy or the phone's own code detection reads the code itself, never
// the digits with spaces between them.
//
// The button and the links are Hearth's blue, #0070ad: white reads on it
// at 5.4:1, and it reads on white alike (WCAG AA). One colour for every
// mail, so each looks like Hearth whatever the instance's theme.

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	htmltemplate "html/template"
	"strings"
	texttemplate "text/template"
)

// logoPNG is Hearth's icon (web/public/favicon.svg at 64 px, drawn at
// 28 px: sharp on high-density screens).
//
//go:embed logo.png
var logoPNG []byte

// Suite is what mails call the installation: name, the one its admin gave
// it, or Hearth Suite where nobody did.
func Suite(name string) string {
	if name == "" || name == "Hearth" {
		return "Hearth Suite"
	}
	return name
}

// LogoCID is the Content-ID of the mark inside a letter.
const LogoCID = "hearth-logo"

// Letter is what one mail says. Only Subject, Heading and Why are
// needed; every other part shows when set.
type Letter struct {
	Subject string `json:"subject"`
	// Preheader is the line a mail list shows after the subject; empty:
	// the lead, else the heading.
	Preheader string `json:"preheader,omitempty"`
	Heading   string `json:"heading"`
	// Lead is one short line under the heading.
	Lead string `json:"lead,omitempty"`
	// Quote is someone's own words (a sharer's note, an event's
	// description), with QuoteFrom naming them ("" none).
	Quote     string `json:"quote,omitempty"`
	QuoteFrom string `json:"quoteFrom,omitempty"`
	// Code is a one-time code, shown large.
	Code string `json:"code,omitempty"`
	// Button and URL are the one action.
	Button string `json:"button,omitempty"`
	URL    string `json:"url,omitempty"`
	// Links are quieter choices under the button (Maybe, Decline).
	Links []Link `json:"links,omitempty"`
	// Facts are label and value rows (When, Where, Document).
	Facts []Fact `json:"facts,omitempty"`
	// Sections are titled groups of facts, for a report (the weekly
	// summary).
	Sections []Section `json:"sections,omitempty"`
	// Note is a muted line after the action.
	Note string `json:"note,omitempty"`
	// Why is the footer: why this mail came, and what to do if it was
	// not expected.
	Why string `json:"why"`
	// Site is Hearth's address (https://cloud.example.org), named in the
	// footer.
	Site string `json:"site,omitempty"`
}

// Link is a quiet link: its words and where it goes.
type Link struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

// Fact is one row: a label and a value; URL makes the value a link,
// Detail is a muted remark after it.
type Fact struct {
	Label  string `json:"label,omitempty"`
	Value  string `json:"value"`
	Detail string `json:"detail,omitempty"`
	URL    string `json:"url,omitempty"`
}

// Section is a titled group of facts with an optional link under them.
type Section struct {
	Title string `json:"title"`
	Facts []Fact `json:"facts,omitempty"`
	// Empty is said when there are no facts ("Nothing needs your
	// attention").
	Empty string `json:"empty,omitempty"`
	Link  *Link  `json:"link,omitempty"`
}

// view is a letter as the templates read it.
type view struct {
	Letter
	// Logo is the mark's src: cid: in a mail, a data: URL in a page.
	Logo htmltemplate.URL
	// Inert draws links without addresses (a preview to look at, not
	// press).
	Inert bool
}

// Host is the site without its scheme.
func (v view) Host() string {
	_, h, ok := strings.Cut(v.Site, "://")
	if !ok {
		h = v.Site
	}
	return strings.TrimRight(h, "/")
}

// Pre is the preheader.
func (v view) Pre() string {
	switch {
	case v.Preheader != "":
		return v.Preheader
	case v.Lead != "":
		return v.Lead
	}
	return v.Heading
}

// Render writes the letter's text and HTML parts. The HTML shows the
// mark by its Content-ID: Message attaches it.
func (l Letter) Render() (text, html string, err error) {
	return l.render(view{Logo: htmltemplate.URL("cid:" + LogoCID)})
}

// Page is the letter's HTML as a page on its own: the mark inside it as
// a data: URL, and, when inert, links that lead nowhere. For previews
// (Administration, Signing) and the design's screenshots.
func (l Letter) Page(inert bool) (string, error) {
	_, h, err := l.render(view{Logo: htmltemplate.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(logoPNG)), Inert: inert})
	return h, err
}

func (l Letter) render(v view) (string, string, error) {
	v.Letter = l
	var t, h bytes.Buffer
	if err := letterText.Execute(&t, v); err != nil {
		return "", "", err
	}
	if err := letterHTML.Execute(&h, v); err != nil {
		return "", "", err
	}
	return t.String(), h.String(), nil
}

// Message is the letter as a mail to to: both parts, and the mark
// attached inline.
func (l Letter) Message(to string) (Message, error) {
	t, h, err := l.Render()
	if err != nil {
		return Message{}, err
	}
	return Message{To: to, Subject: oneLine(l.Subject), Text: t, HTML: h,
		Attachments: []Attachment{{Name: "hearth.png", Type: "image/png", Data: logoPNG, ContentID: LogoCID}}}, nil
}

// MustMessage is Message for letters whose templates cannot fail on
// their values (every value is a string): a failure is a broken
// template, found by the tests.
func (l Letter) MustMessage(to string) Message {
	m, err := l.Message(to)
	if err != nil {
		panic(err)
	}
	return m
}

// oneLine keeps a header on one line.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// wide puts a fact's value under its label (long values on a phone).
func wide(f Fact) bool { return len(f.Label)+len(f.Value) > 44 || f.Label == "" }

var funcs = map[string]any{"wide": wide}

var letterText = texttemplate.Must(texttemplate.New("t").Funcs(funcs).Parse(`{{.Heading}}
{{if .Lead}}
{{.Lead}}
{{end}}{{if .Quote}}
{{if .QuoteFrom}}{{.QuoteFrom}} wrote:
{{end}}{{.Quote}}
{{end}}{{if .Code}}
{{.Code}}
{{end}}{{if .Facts}}
{{range .Facts}}{{if .Label}}{{.Label}}: {{end}}{{.Value}}{{if .Detail}} ({{.Detail}}){{end}}{{if .URL}}{{if ne .URL .Value}} {{.URL}}{{end}}{{end}}
{{end}}{{end}}{{if .URL}}
{{.Button}}:
{{.URL}}
{{end}}{{if .Links}}{{if not .URL}}
{{end}}{{range .Links}}{{.Text}}: {{.URL}}
{{end}}{{end}}{{range .Sections}}
{{.Title}}
{{if not .Facts}}{{.Empty}}
{{end}}{{range .Facts}}- {{if .Label}}{{.Label}}: {{end}}{{.Value}}{{if .Detail}} ({{.Detail}}){{end}}{{if .URL}} {{.URL}}{{end}}
{{end}}{{with .Link}}{{.Text}}: {{.URL}}
{{end}}{{end}}{{if .Note}}
{{.Note}}
{{end}}
{{"-- "}}
{{.Why}}
{{if .Site}}Hearth Suite, {{.Host}}
{{else}}Hearth Suite
{{end}}`))

var letterHTML = htmltemplate.Must(htmltemplate.New("h").Funcs(funcs).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark"><meta name="supported-color-schemes" content="light dark">
<meta name="format-detection" content="telephone=no,date=no,address=no,email=no">
<title>{{.Subject}}</title>
<style>
:root { color-scheme: light dark; supported-color-schemes: light dark; }
body { margin: 0; padding: 0; }
a { text-decoration: none; }
@media (prefers-color-scheme: dark) {
  .hx-page { background: #1b1a19 !important; }
  .hx-card { background: #252423 !important; border-color: #3b3a39 !important; }
  .hx-text, .hx-text td, .hx-text p, .hx-text div, .hx-text h1, .hx-text h2 { color: #f3f2f1 !important; }
  .hx-text .hx-muted, .hx-text td.hx-muted, .hx-text div.hx-muted, .hx-text p.hx-muted, .hx-foot, .hx-foot td { color: #c8c6c4 !important; }
  .hx-well { background: #323130 !important; border-color: #3b3a39 !important; }
  .hx-rule { border-color: #3b3a39 !important; }
  .hx-link, .hx-text a.hx-link { color: #6cb8f6 !important; }
}
@media (max-width: 480px) {
  .hx-pad { padding-left: 20px !important; padding-right: 20px !important; }
  .hx-code { font-size: 30px !important; letter-spacing: 6px !important; }
  .hx-btn a { display: block !important; text-align: center !important; }
  .hx-btn { width: 100% !important; }
}
{{if .Inert}}a { cursor: default; }
{{end}}</style></head>
<body class="hx-page" style="margin:0;padding:0;background:#f5f5f5;-webkit-text-size-adjust:100%">
<div style="display:none;max-height:0;max-width:0;overflow:hidden;opacity:0;mso-hide:all">{{.Pre}}&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;</div>
<table role="presentation" class="hx-page" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#f5f5f5" style="background:#f5f5f5">
<tr><td align="center" style="padding:28px 12px">
<!--[if mso]><table role="presentation" width="560" cellpadding="0" cellspacing="0" border="0"><tr><td><![endif]-->
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width:560px">
<tr><td class="hx-pad" style="padding:0 4px 16px">
<table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>
<td valign="middle" style="padding-right:10px"><img src="{{.Logo}}" width="28" height="28" alt="" style="display:block;width:28px;height:28px;border:0;border-radius:6px"></td>
<td valign="middle" class="hx-foot" style="font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:17px;line-height:28px;color:#242424">Hearth Suite</td>
</tr></table>
</td></tr>
<tr><td>
<table role="presentation" class="hx-card hx-text" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#ffffff" style="background:#ffffff;border:1px solid #e0e0e0;border-radius:8px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#242424;font-size:16px;line-height:1.5">
<tr><td class="hx-pad" style="padding:32px 32px 28px">
<h1 style="margin:0;font-size:22px;line-height:1.3;font-weight:600;color:#242424">{{.Heading}}</h1>
{{if .Lead}}<p class="hx-muted" style="margin:8px 0 0;color:#424242">{{.Lead}}</p>{{end}}
{{if .Quote}}<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin:20px 0 0"><tr>
<td class="hx-well" bgcolor="#f5f5f5" style="background:#f5f5f5;border-left:3px solid #d1d1d1;padding:12px 16px">
{{if .QuoteFrom}}<div class="hx-muted" style="font-size:13px;color:#616161;margin:0 0 4px">{{.QuoteFrom}}</div>{{end}}
<div style="white-space:pre-wrap;color:#242424">{{.Quote}}</div></td></tr></table>{{end}}
{{if .Code}}<table role="presentation" cellpadding="0" cellspacing="0" border="0" style="margin:24px 0 0"><tr>
<td class="hx-well" bgcolor="#f5f5f5" style="background:#f5f5f5;border:1px solid #e0e0e0;border-radius:8px;padding:14px 22px 14px 30px">
<div class="hx-code" style="font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,'Liberation Mono',monospace;font-size:34px;line-height:1.2;letter-spacing:8px;color:#242424;font-variant-numeric:tabular-nums;-webkit-user-select:all;user-select:all">{{.Code}}</div>
</td></tr></table>{{end}}
{{if .Facts}}<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin:24px 0 0;font-size:15px">
{{range .Facts}}{{if wide .}}<tr><td colspan="2" class="hx-rule" style="padding:9px 0;border-top:1px solid #ebebeb;word-break:break-word">{{if .Label}}<div class="hx-muted" style="color:#616161">{{.Label}}</div>{{end}}<div>{{if .URL}}<a class="hx-link" {{if not $.Inert}}href="{{.URL}}" {{end}}style="color:#0070ad">{{.Value}}</a>{{else}}{{.Value}}{{end}}{{if .Detail}} <span class="hx-muted" style="color:#616161;font-size:13px">({{.Detail}})</span>{{end}}</div></td></tr>
{{else}}<tr><td class="hx-muted hx-rule" valign="top" style="padding:9px 16px 9px 0;border-top:1px solid #ebebeb;color:#616161;white-space:nowrap;width:1%">{{.Label}}</td>
<td class="hx-rule" valign="top" style="padding:9px 0;border-top:1px solid #ebebeb;word-break:break-word">{{if .URL}}<a class="hx-link" {{if not $.Inert}}href="{{.URL}}" {{end}}style="color:#0070ad">{{.Value}}</a>{{else}}{{.Value}}{{end}}{{if .Detail}} <span class="hx-muted" style="color:#616161;font-size:13px">({{.Detail}})</span>{{end}}</td></tr>
{{end}}{{end}}</table>{{end}}
{{range .Sections}}<h2 style="margin:28px 0 6px;font-size:17px;line-height:1.3;font-weight:600;color:#242424">{{.Title}}</h2>
{{if not .Facts}}<p class="hx-muted" style="margin:0;font-size:15px;color:#424242">{{.Empty}}</p>{{end}}
{{if .Facts}}<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="font-size:15px">
{{range .Facts}}{{if wide .}}<tr><td colspan="2" class="hx-rule" style="padding:8px 0;border-top:1px solid #ebebeb;word-break:break-word">{{if .Label}}<div class="hx-muted" style="color:#616161">{{.Label}}</div>{{end}}<div>{{if .URL}}<a class="hx-link" {{if not $.Inert}}href="{{.URL}}" {{end}}style="color:#0070ad">{{.Value}}</a>{{else}}{{.Value}}{{end}}{{if .Detail}} <span class="hx-muted" style="color:#616161;font-size:13px">({{.Detail}})</span>{{end}}</div></td></tr>
{{else}}<tr><td class="hx-muted hx-rule" valign="top" style="padding:8px 16px 8px 0;border-top:1px solid #ebebeb;color:#616161">{{.Label}}</td>
<td class="hx-rule" valign="top" align="right" style="padding:8px 0;border-top:1px solid #ebebeb;white-space:nowrap">{{if .URL}}<a class="hx-link" {{if not $.Inert}}href="{{.URL}}" {{end}}style="color:#0070ad">{{.Value}}</a>{{else}}{{.Value}}{{end}}{{if .Detail}} <span class="hx-muted" style="color:#616161;font-size:13px">({{.Detail}})</span>{{end}}</td></tr>
{{end}}{{end}}</table>{{end}}
{{with .Link}}<p style="margin:8px 0 0;font-size:15px"><a class="hx-link" {{if not $.Inert}}href="{{.URL}}" {{end}}style="color:#0070ad">{{.Text}}</a></p>{{end}}
{{end}}{{if .URL}}<table role="presentation" class="hx-btn" cellpadding="0" cellspacing="0" border="0" style="margin:28px 0 0"><tr>
<td bgcolor="#0070ad" style="background:#0070ad;border-radius:6px"><a {{if not .Inert}}href="{{.URL}}" {{end}}style="display:inline-block;padding:12px 26px;font-size:16px;line-height:1.25;color:#ffffff;text-decoration:none;border-radius:6px">{{.Button}}</a></td>
</tr></table>{{end}}
{{if .Links}}<p style="margin:16px 0 0;font-size:15px">{{range $i, $l := .Links}}{{if $i}}<span class="hx-muted" style="color:#9e9e9e">&nbsp;&nbsp;&middot;&nbsp;&nbsp;</span>{{end}}<a class="hx-link" {{if not $.Inert}}href="{{$l.URL}}" {{end}}style="color:#0070ad">{{$l.Text}}</a>{{end}}</p>{{end}}
{{if .Note}}<p class="hx-muted" style="margin:20px 0 0;font-size:14px;color:#616161">{{.Note}}</p>{{end}}
</td></tr>
</table>
</td></tr>
<tr><td class="hx-pad hx-foot" style="padding:16px 4px 0;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:12px;line-height:1.5;color:#707070">
{{.Why}}{{if .Site}}<br>Hearth Suite, {{.Host}}{{end}}
</td></tr>
</table>
<!--[if mso]></td></tr></table><![endif]-->
</td></tr></table>
</body></html>
`))

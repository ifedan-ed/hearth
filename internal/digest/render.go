package digest

import (
	"bytes"
	htmltemplate "html/template"
	"math"
	"strconv"
	"strings"
	texttemplate "text/template"
	"time"

	hmail "hearth/internal/mail"
)

// Render writes the report as a mail: a plain text part, and an HTML part
// built for mail clients (tables, inline styles, 600 px wide at most,
// nothing loaded from elsewhere), in the instance's colour. To is left for
// the sender to fill in.
func Render(r *Report) (hmail.Message, error) {
	v := view{Report: r, Period: period(r.Since, r.Until, r.Zone), Head: r.Color, OnHead: onColor(r.Color), Link: linkColor(r.Color),
		Settings: r.Origin + "/admin/digest"}
	switch n := len(r.Attention); n {
	case 0:
		v.Status = "Nothing needs your attention"
	case 1:
		v.Status = "1 thing needs your attention"
	default:
		v.Status = strconv.Itoa(n) + " things need your attention"
	}
	var t, h bytes.Buffer
	if err := textTmpl.Execute(&t, v); err != nil {
		return hmail.Message{}, err
	}
	if err := htmlTmpl.Execute(&h, v); err != nil {
		return hmail.Message{}, err
	}
	subject := r.Instance + " weekly summary: " + strings.ToLower(v.Status[:1]) + v.Status[1:]
	if r.Preview {
		subject = "Preview: " + subject
	}
	return hmail.Message{Subject: subject, Text: t.String(), HTML: h.String()}, nil
}

// view is what the templates read.
type view struct {
	*Report
	Period, Status string
	// Head is the header's colour and OnHead the text on it; Link is the
	// links' colour, the instance's when it reads well on white.
	Head, OnHead, Link string
	Settings           string
}

// Host is Hearth's address without the scheme.
func (v view) Host() string {
	_, h, _ := strings.Cut(v.Origin, "://")
	return h
}

// URL makes a path absolute.
func (v view) URL(path string) string { return v.Origin + path }

// period is the week in words, in the summary's time zone:
// "17 to 24 November 2026".
func period(since, until time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	a, b := since.In(loc), until.In(loc)
	switch {
	case a.Year() != b.Year():
		return a.Format("2 January 2006") + " to " + b.Format("2 January 2006")
	case a.Month() != b.Month():
		return a.Format("2 January") + " to " + b.Format("2 January 2006")
	}
	return strconv.Itoa(a.Day()) + " to " + b.Format("2 January 2006")
}

// rgb reads #rrggbb; a value that is not one reads as Hearth's blue.
func rgb(hex string) (r, g, b float64) {
	if len(hex) == 7 && hex[0] == '#' {
		if v, err := strconv.ParseUint(hex[1:], 16, 32); err == nil {
			return float64(v >> 16 & 0xff), float64(v >> 8 & 0xff), float64(v & 0xff)
		}
	}
	return 0, 0x70, 0xad
}

// luminance is WCAG's relative luminance.
func luminance(hex string) float64 {
	lin := func(c float64) float64 {
		c /= 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	r, g, b := rgb(hex)
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

// contrast is WCAG's contrast ratio of two colours.
func contrast(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// onColor is white or near-black, whichever reads better on c.
func onColor(c string) string {
	if contrast(c, "#ffffff") >= contrast(c, "#1f1b16") {
		return "#ffffff"
	}
	return "#1f1b16"
}

// linkColor is c when it reads on white (4.5:1, WCAG AA for text), else
// a dark blue.
func linkColor(c string) string {
	if contrast(c, "#ffffff") >= 4.5 {
		return c
	}
	return "#0b5c8a"
}

var funcs = map[string]any{
	// wide rows put the value under the label (long values on a phone).
	"wide":  func(r Row) bool { return len(r.Value) > 34 },
	"upper": strings.ToUpper,
}

var textTmpl = texttemplate.Must(texttemplate.New("t").Funcs(funcs).Parse(`{{.Instance}} weekly summary
{{.Period}}{{if .Preview}} (preview){{end}}

NEEDS YOUR ATTENTION
{{if not .Attention}}
Nothing needs your attention.
{{else}}{{range .Attention}}
- {{.Title}}
  {{.Detail}}{{if .Link}}
  {{$.URL .Link}}{{end}}
{{end}}{{end}}{{range .Sections}}
{{upper .Title}}
{{range .Rows}}{{if .Label}}  {{.Label}}: {{else}}    {{end}}{{.Value}}{{if .Change}} ({{.Change}} on the week){{end}}
{{end}}  {{.LinkText}}: {{$.URL .Link}}
{{end}}
--
Sent by Hearth at {{.Host}} to its admins.
Change or switch off: {{.Settings}}
`))

var htmlTmpl = htmltemplate.Must(htmltemplate.New("h").Funcs(funcs).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light"><meta name="supported-color-schemes" content="light">
<title>{{.Instance}} weekly summary</title></head>
<body style="margin:0;padding:0;background:#f3f1ee;-webkit-text-size-adjust:100%">
<div style="display:none;max-height:0;overflow:hidden;opacity:0">{{.Status}}.</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background:#f3f1ee">
<tr><td align="center" style="padding:24px 12px">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width:600px;background:#ffffff;border-radius:10px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#1f1b16;line-height:1.45">
<tr><td style="background:{{.Head}};color:{{.OnHead}};padding:20px 24px;border-radius:10px 10px 0 0">
<div style="font-size:13px">{{.Instance}}</div>
<div style="font-size:22px;font-weight:600;margin:2px 0">Weekly summary</div>
<div style="font-size:14px">{{.Period}}</div>
</td></tr>
{{if .Preview}}<tr><td style="padding:10px 24px 0;font-size:13px;color:#6d655b">A preview, sent on request: the seven days up to now.</td></tr>{{end}}
<tr><td style="padding:20px 24px 4px">
<h2 style="font-size:17px;margin:0 0 10px;font-weight:600">Needs your attention</h2>
{{if not .Attention}}<div style="border-left:4px solid #15803d;background:#eefaf1;padding:10px 12px;border-radius:4px;font-size:15px">Nothing needs your attention.</div>
{{else}}{{range .Attention}}<div style="border-left:4px solid #c2410c;background:#fff3eb;padding:10px 12px;margin:0 0 8px;border-radius:4px">
<div style="font-size:15px;font-weight:600">{{.Title}}</div>
<div style="font-size:14px;color:#4a423a;margin-top:2px">{{.Detail}}</div>
{{if .Link}}<div style="font-size:14px;margin-top:4px"><a href="{{$.URL .Link}}" style="color:{{$.Link}}">Open in Administration</a></div>{{end}}
</div>
{{end}}{{end}}</td></tr>
{{range .Sections}}<tr><td style="padding:18px 24px 2px">
<h2 style="font-size:17px;margin:0 0 6px;font-weight:600">{{.Title}}</h2>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="font-size:14px;border-collapse:collapse">
{{range .Rows}}{{if wide .}}<tr><td colspan="2" style="padding:7px 0;border-bottom:1px solid #ece8e2">{{if .Label}}<div style="color:#5b5148">{{.Label}}</div>{{end}}<div>{{.Value}}</div></td></tr>
{{else}}<tr><td style="padding:7px 12px 7px 0;border-bottom:1px solid #ece8e2;color:#5b5148">{{.Label}}</td><td align="right" style="padding:7px 0;border-bottom:1px solid #ece8e2;white-space:nowrap">{{.Value}}{{if .Change}} <span style="color:#6d655b;font-size:13px">({{.Change}})</span>{{end}}</td></tr>
{{end}}{{end}}</table>
<div style="font-size:14px;margin:8px 0 0"><a href="{{$.URL .Link}}" style="color:{{$.Link}}">{{.LinkText}}</a></div>
</td></tr>
{{end}}<tr><td style="padding:22px 24px 20px;font-size:12px;color:#6d655b;border-top:1px solid #ece8e2">
Changes in brackets are on the week before. Sent by Hearth at {{.Host}} to its admins. <a href="{{.Settings}}" style="color:#6d655b">Change or switch off</a>
</td></tr>
</table>
</td></tr></table>
</body></html>
`))

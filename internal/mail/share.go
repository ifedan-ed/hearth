package mail

import (
	"bytes"
	htmltemplate "html/template"
	"strings"
	texttemplate "text/template"
	"time"
)

// Share is what a share-by-mail invitation says.
type Share struct {
	// Sharer is the name of the person who shared.
	Sharer string
	// SharerEmail, when known, becomes Reply-To.
	SharerEmail string
	// Item is the file or folder's name; Folder says which it is.
	Item   string
	Folder bool
	// Link opens it.
	Link string
	// Expires, when set, is when the link stops working.
	Expires *time.Time
	// Password says the link needs a password (sent separately, never here).
	Password bool
	// Note is the sharer's own message, if any.
	Note string
	// Guest: the mail goes to a guest, who signs in with a code mailed to
	// this address; the link opens the sign-in, then what is shared.
	Guest bool
}

func (s Share) Kind() string {
	if s.Folder {
		return "folder"
	}
	return "file"
}

// ExpiresText is the expiry date in words, or "".
func (s Share) ExpiresText() string {
	if s.Expires == nil {
		return ""
	}
	return s.Expires.Format("2 January 2006")
}

var shareText = texttemplate.Must(texttemplate.New("t").Parse(`{{.Sharer}} shared the {{.Kind}} "{{.Item}}" with you.
{{if .Note}}
{{.Note}}
{{end}}
Open it: {{.Link}}
{{if .Guest}}
Sign in with a code sent to this address. No password is needed.
{{end}}{{if .Password}}
It needs a password, which {{.Sharer}} will give you.
{{end}}{{if .ExpiresText}}
The link works until {{.ExpiresText}}.
{{end}}
--
Sent by Hearth
`))

var shareHTML = htmltemplate.Must(htmltemplate.New("h").Parse(`<!doctype html>
<html><body style="font-family:system-ui,sans-serif;color:#1f1b16;line-height:1.5">
<p>{{.Sharer}} shared the {{.Kind}} <b>{{.Item}}</b> with you.</p>
{{if .Note}}<p style="white-space:pre-wrap;border-left:3px solid #e4dfd7;padding-left:10px">{{.Note}}</p>{{end}}
<p><a href="{{.Link}}" style="display:inline-block;background:#0070ad;color:#fff;padding:10px 16px;border-radius:7px;text-decoration:none">Open {{.Item}}</a></p>
{{if .Guest}}<p>Sign in with a code sent to this address. No password is needed.</p>{{end}}
{{if .Password}}<p>It needs a password, which {{.Sharer}} will give you.</p>{{end}}
{{if .ExpiresText}}<p>The link works until {{.ExpiresText}}.</p>{{end}}
<p style="color:#6d655b;font-size:13px">Sent by Hearth</p>
</body></html>
`))

// ShareMessage writes the invitation to to.
func ShareMessage(to string, s Share) (Message, error) {
	var t, h bytes.Buffer
	if err := shareText.Execute(&t, s); err != nil {
		return Message{}, err
	}
	if err := shareHTML.Execute(&h, s); err != nil {
		return Message{}, err
	}
	subject := s.Sharer + " shared " + strings.TrimSpace(s.Item) + " with you"
	return Message{To: to, Subject: subject, Text: t.String(), HTML: h.String(), ReplyTo: s.SharerEmail}, nil
}

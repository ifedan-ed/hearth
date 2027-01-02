// Package pdf is the Copilot's PDF tools, offered on demand
// (tool.OnDemand): reading a PDF's form, filling it in, and sending a
// PDF for signing. Filling and sending are proposals the person sees
// field by field, value by value, signer by signer, and confirms with
// one click; nothing is written or sent before that.
//
// Every call goes through the PDF tools' own services as the person:
// pdfops.Service (the form's fields, filling them as a new version of
// the file over the version shown, finding the places to sign) and
// signing.Service (the request, its signers and their invitations), so
// the rights are the web app's.
package pdf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	filesvc "hearth/internal/files"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfops"
	"hearth/internal/signing"
	"hearth/internal/users"
)

// Deps is what the module works with.
type Deps struct {
	PDF   *pdfops.Service
	Files *filesvc.Service
	// Signing is a function because the signing service is made after
	// the Copilot (it needs Office, which needs the Copilot); nil, or
	// one answering nil, leaves request_signatures out.
	Signing func() *signing.Service
	// Users finds signers named by their user name.
	Users *users.Service
}

type module struct{ Deps }

// Module is the PDF tools.
func Module(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "pdf_actions", Tools: []*tool.Tool{m.readForm(), m.fill(), m.requestSignatures()},
		OnDemand: &tool.OnDemand{Summary: "fill PDF forms; send PDFs for signing",
			Hints: []string{"pdf", "form", "fill", "sign", "signature", "signatures"}}}
}

func (m module) on() bool { return m.PDF.Enabled() && m.Files != nil }

func (m module) signingOn() bool {
	return m.on() && m.Users != nil && m.Signing != nil && m.Signing() != nil
}

// Request defaults, as the web app's new request starts: it closes after
// 30 days and reminds signers every 3.
const (
	defaultExpiry = 30
	defaultRemind = 3
)

// pdfAt is a PDF of the person's by its path.
func (m module) pdfAt(ctx context.Context, c *tool.Call) (filesvc.Node, error) {
	p := strings.TrimSpace(c.Args.Str("path"))
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = path.Clean(p)
	n, err := m.Files.Stat(ctx, c.Person.Files, p)
	if errors.Is(err, filesvc.ErrNotFound) {
		return n, tool.Refuse("there is no " + p + " in your files")
	}
	if err != nil {
		return n, err
	}
	if n.IsDir || !strings.EqualFold(path.Ext(n.Name), ".pdf") {
		return n, tool.Refuse(n.Name + " is not a PDF")
	}
	c.Args["path"] = n.Path
	return n, nil
}

// shownValue is a field's value on a card or for the model.
func shownValue(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	switch x := v.(type) {
	case nil:
		return "(empty)"
	case bool:
		if x {
			return "checked"
		}
		return "not checked"
	case string:
		if x == "" || x == "Off" {
			return "(empty)"
		}
		return x
	case []any:
		var s []string
		for _, e := range x {
			s = append(s, fmt.Sprint(e))
		}
		return strings.Join(s, ", ")
	}
	return string(raw)
}

func (m module) readForm() *tool.Tool {
	return &tool.Tool{
		Name:  "read_pdf_form",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Read a PDF form",
		Description: "List a PDF form's fields (path in the person's files): each field's name (what fill_pdf_form takes), kind, " +
			"the text printed beside it, its options and its value now.",
		Params: `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`,
		Access: tool.Access{Area: "pdf", Check: "pdfops.Service as the person: read on the file"},
		Needs:  m.on, Cites: []string{"file"}, Parallel: true,
		Timeout: time.Minute, MaxResult: 30000,
		Label: func(a tool.Args) string { return "Reading the form " + path.Base(a.Str("path")) },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			n, err := m.pdfAt(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			form, err := m.PDF.FormFields(ctx, c.Person.Files, n.ID)
			if err != nil {
				return tool.Result{}, err
			}
			num, err := c.Sources.Number(ctx, "file", strconv.FormatInt(n.ID, 10), n.Name, filesvc.WebLink(n.Path), n.Path)
			if err != nil {
				return tool.Result{}, err
			}
			if len(form.Fields) == 0 {
				return tool.Result{Text: fmt.Sprintf("[%d] %s has no form fields.", num, n.Name), Note: "no fields"}, nil
			}
			lines := []string{fmt.Sprintf("[%d] %s, %s:", num, n.Name, tool.Count(len(form.Fields), "field"))}
			for _, f := range form.Fields {
				line := fmt.Sprintf("- %q (%s, page %d", f.Name, f.Type, f.Page)
				if len(f.Options) > 0 {
					line += ", options " + strings.Join(f.Options, " | ")
				}
				if f.Required {
					line += ", required"
				}
				if w := f.Rules.Words(); w != "" {
					line += ", takes " + w
				}
				if f.ReadOnly {
					line += ", read only"
				}
				line += ")"
				if f.Label != "" {
					line += " beside: " + strconv.Quote(f.Label)
				}
				lines = append(lines, line+"; now: "+shownValue(f.Value))
			}
			return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(len(form.Fields), "field")}, nil
		},
	}
}

func (m module) fill() *tool.Tool {
	return &tool.Tool{
		Name:  "fill_pdf_form",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Fill in a PDF form",
		Kind:  tool.Action,
		Description: "Fill in fields of a PDF form of the person's (names from read_pdf_form): text for text fields, an option for choices and radio " +
			"buttons, true or false for check boxes, a list for list boxes. Saved as a new version; the form as it was stays a version.",
		Params: `{"type":"object","properties":{"path":{"type":"string"},"values":{"type":"object","description":"Field name to value"}},"required":["path","values"]}`,
		Access: tool.Access{Area: "pdf", Check: "pdfops.Service as the person: write on the file, written only over the version shown (If-Match); signed PDFs and dynamic XFA forms refused"},
		Needs:  m.on, Cites: []string{"file"},
		Timeout: 2 * time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Filling in " + path.Base(a.Str("path")) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			n, _, fields, err := m.planFill(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			return tool.Proposal{Summary: fmt.Sprintf("Fill in %s of %s", tool.Count(len(fields)-1, "field"), n.Name), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			n, values, _, err := m.planFill(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			d, err := m.PDF.FillForm(ctx, c.Person.Files, n.ID, c.Args.Str("etag"), values)
			if errors.Is(err, filesvc.ErrPrecondition) {
				return tool.Result{}, tool.Refuse(n.Name + " changed while waiting; read the form again and propose the values anew")
			}
			if err != nil {
				return tool.Result{}, err
			}
			num, err := c.Sources.Number(ctx, "file", strconv.FormatInt(d.ID, 10), d.Name, filesvc.WebLink(d.Path), d.Path)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: filled in %s of [%d] %s.", tool.Count(len(values), "field"), num, d.Name), Note: "filled in",
				Link: filesvc.WebLink(d.Path)}, nil
		},
	}
}

// planFill checks every value against the form as it is now (the field
// exists, may be filled, takes such a value) and makes the card: one
// line a field, before and after. The values are written back as the
// engine takes them.
func (m module) planFill(ctx context.Context, c *tool.Call) (filesvc.Node, map[string]any, []tool.ActionField, error) {
	n, err := m.pdfAt(ctx, c)
	if err != nil {
		return n, nil, nil, err
	}
	if !n.Perm.Has(filesvc.PermUpdate) {
		return n, nil, nil, tool.Refuse("you may not change " + n.Name)
	}
	in, _ := c.Args["values"].(map[string]any)
	if len(in) == 0 {
		return n, nil, nil, tool.Refuse("values names no field")
	}
	form, err := m.PDF.FormFields(ctx, c.Person.Files, n.ID)
	if err != nil {
		return n, nil, nil, err
	}
	if seen := c.Args.Str("etag"); seen != "" && seen != form.Doc.ETag {
		return n, nil, nil, tool.Refuse(n.Name + " changed after this was proposed; read the form again and propose the values anew")
	}
	byName := map[string]pdfops.PDFFormField{}
	for _, f := range form.Fields {
		byName[f.Name] = f
	}
	names := make([]string, 0, len(in))
	for k := range in {
		names = append(names, k)
	}
	// The card follows the form's own order.
	order := map[string]int{}
	for i, f := range form.Fields {
		order[f.Name] = i
	}
	sort.SliceStable(names, func(i, j int) bool { return order[names[i]] < order[names[j]] })
	values := map[string]any{}
	fields := []tool.ActionField{{Label: "Saved", Value: "as a new version of " + n.Path + "; the form as it was stays a version"}}
	for _, name := range names {
		f, ok := byName[name]
		if !ok {
			return n, nil, nil, tool.Refuse("the form has no field " + strconv.Quote(name) + "; read_pdf_form lists them")
		}
		v, err := fieldValue(f, in[name])
		if err != nil {
			return n, nil, nil, err
		}
		values[name] = v
		raw, _ := json.Marshal(v)
		label := f.Name
		if f.Label != "" {
			label = f.Label + " (" + f.Name + ")"
		}
		fields = append(fields, tool.ActionField{Label: label, Value: shownValue(f.Value) + "\n→ " + shownValue(raw)})
	}
	c.Args["values"], c.Args["etag"] = values, form.Doc.ETag
	return n, values, fields, nil
}

// fieldValue checks one value for its field and gives it as form_fill
// takes it.
func fieldValue(f pdfops.PDFFormField, v any) (any, error) {
	bad := func(want string) error {
		return tool.Refuse(fmt.Sprintf("%q is a %s field: give %s", f.Name, f.Type, want))
	}
	if f.ReadOnly {
		return nil, tool.Refuse(strconv.Quote(f.Name) + " is read only")
	}
	inOptions := func(s string) error {
		if len(f.Options) > 0 && !slices.Contains(f.Options, s) && !f.Editable {
			return tool.Refuse(fmt.Sprintf("%q takes one of: %s", f.Name, strings.Join(f.Options, " | ")))
		}
		return nil
	}
	switch f.Type {
	case "text":
		var s string
		switch x := v.(type) {
		case string:
			s = x
		case float64:
			s = strconv.FormatFloat(x, 'f', -1, 64)
		default:
			return nil, bad("text")
		}
		if f.MaxLen > 0 && len([]rune(s)) > f.MaxLen {
			return nil, tool.Refuse(fmt.Sprintf("%q takes at most %d characters", f.Name, f.MaxLen))
		}
		// The field's rules, as the form's readers enforce them.
		if f.Rules != nil {
			if msg := f.Rules.Check(s); msg != "" {
				return nil, tool.Refuse(fmt.Sprintf("%q: %s", f.Name, msg))
			}
		}
		return s, nil
	case "checkbox":
		switch x := v.(type) {
		case bool:
			return x, nil
		case string:
			switch strings.ToLower(x) {
			case "true", "yes", "on", "checked":
				return true, nil
			case "false", "no", "off", "":
				return false, nil
			}
			if len(f.Options) > 1 {
				return x, inOptions(x)
			}
		}
		return nil, bad("true or false")
	case "radio", "combo":
		s, ok := v.(string)
		if !ok {
			return nil, bad("one of its options")
		}
		return s, inOptions(s)
	case "list":
		var out []string
		switch x := v.(type) {
		case string:
			out = []string{x}
		case []string: // as this gave it for the card, on the confirmed run
			out = x
		case []any:
			for _, e := range x {
				s, ok := e.(string)
				if !ok {
					return nil, bad("a list of its options")
				}
				out = append(out, s)
			}
		default:
			return nil, bad("a list of its options")
		}
		for _, s := range out {
			if err := inOptions(s); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	return nil, tool.Refuse(fmt.Sprintf("%q is a %s field, which is not filled in here", f.Name, f.Type))
}

// signer is one signer as the card shows and Create takes them.
type signer struct {
	in    signing.NewRequestSigner
	shown string
	told  string
}

func (m module) requestSignatures() *tool.Tool {
	return &tool.Tool{
		Name:  "request_signatures",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Send a PDF for signing",
		Kind:  tool.Action,
		Description: "Send a PDF of the person's for signing. signers: Hearth people by user name, others by name and email, in signing order. " +
			"The places to sign are the ones found on the PDF (signature, date, name), one signature block a signer in order; refused when none are found.",
		Params: `{"type":"object","properties":{"path":{"type":"string"},"signers":{"type":"array","items":{"type":"object","properties":` +
			`{"username":{"type":"string"},"name":{"type":"string"},"email":{"type":"string"}}}},"ordered":{"type":"boolean","description":"One after another (default), or all at once"},` +
			`"message":{"type":"string"},"expires_days":{"type":"integer","description":"Closes after this many days (default 30; 0 never)"}},"required":["path","signers"]}`,
		Access:  tool.Access{Area: "signing", Check: "signing.Service as the person: read on the file (Create); places found by pdfops.Service as the person"},
		Needs:   m.signingOn,
		Timeout: 3 * time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Preparing " + path.Base(a.Str("path")) + " for signing" },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			n, req, fields, err := m.planRequest(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			return tool.Proposal{Summary: fmt.Sprintf("Send %s to %s for signing", n.Name, tool.Count(len(req.Signers), "signer")), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			_, req, _, err := m.planRequest(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			p := c.Person
			su := signing.User{ID: p.ID, Username: p.Username, DisplayName: p.Name, Email: p.PIM.Email, Guest: p.Files.Guest}
			r, err := m.Signing().Create(ctx, su, req, signing.Client{UserAgent: "Hearth Copilot"})
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: %s is sent for signing.", strconv.Quote(r.Name)), Note: "sent for signing",
				Link: "/pdf/signing/requests/" + strconv.FormatInt(r.ID, 10)}, nil
		},
	}
}

// block is one signature block found on the PDF: the places close
// together (a signature with its date and printed name).
type block struct {
	page   int
	places []pdfdetect.DetectedSuggestion
}

// planRequest is a signing request: the signers checked, the places
// found on the PDF given one block each in order, and the card.
func (m module) planRequest(ctx context.Context, c *tool.Call) (filesvc.Node, signing.NewSignRequest, []tool.ActionField, error) {
	var req signing.NewSignRequest
	n, err := m.pdfAt(ctx, c)
	if err != nil {
		return n, req, nil, err
	}
	if !n.Perm.Has(filesvc.PermShare) {
		return n, req, nil, tool.Refuse("you may not share " + n.Name + ", so others cannot be asked to sign it")
	}
	list, _ := c.Args["signers"].([]any)
	if len(list) == 0 || len(list) > 20 {
		return n, req, nil, tool.Refuse("one to 20 signers")
	}
	codes := m.Signing().CodesOn()
	var signers []signer
	for _, raw := range list {
		a, _ := raw.(map[string]any)
		sg, err := m.signer(ctx, tool.Args(a), codes)
		if err != nil {
			return n, req, nil, err
		}
		signers = append(signers, sg)
	}
	det, err := m.PDF.Detect(ctx, c.Person.Files, n.ID)
	if err != nil {
		return n, req, nil, err
	}
	blocks := signatureBlocks(det.Result.Suggestions)
	if len(blocks) == 0 {
		return n, req, nil, tool.Refuse("no places to sign were found on " + n.Name + "; the person can place them in Files, the PDF's menu, Request signatures")
	}
	if len(blocks) < len(signers) {
		return n, req, nil, tool.Refuse(fmt.Sprintf("%s has %s to sign, for %s; the person can place the others in the signing screen",
			n.Name, tool.Count(len(blocks), "place"), tool.Count(len(signers), "signer")))
	}
	ordered := true
	if _, ok := c.Args["ordered"]; ok {
		ordered = c.Args.Bool("ordered")
	}
	expires := defaultExpiry
	if _, ok := c.Args["expires_days"]; ok {
		expires = int(c.Args.Num("expires_days"))
	}
	if expires < 0 || expires > 365 {
		return n, req, nil, tool.Refuse("expires_days is 0 (never) to 365")
	}
	req = signing.NewSignRequest{FileID: n.ID, Message: strings.TrimSpace(c.Args.Raw("message")), Ordered: ordered,
		ExpiresDays: expires, RemindDays: defaultRemind}
	fields := []tool.ActionField{{Label: "Document", Value: n.Path}}
	for i, sg := range signers {
		req.Signers = append(req.Signers, sg.in)
		var where []string
		for _, pl := range blocks[i].places {
			req.Fields = append(req.Fields, signing.NewSignField{Signer: i, Kind: pl.Kind, Box: box(pl.Page, pl.Box), Label: pl.Label})
			w := pl.Kind
			if pl.Label != "" {
				w += " (" + strconv.Quote(tool.OneLine(pl.Label, 60)) + ")"
			}
			where = append(where, w)
		}
		fields = append(fields, tool.ActionField{Label: fmt.Sprintf("Signer %d", i+1),
			Value: sg.shown + "\npage " + strconv.Itoa(blocks[i].page) + ": " + strings.Join(where, ", ") + "\n" + sg.told})
	}
	if extra := len(blocks) - len(signers); extra > 0 {
		fields = append(fields, tool.ActionField{Label: "Not used", Value: tool.Count(extra, "more place") + " to sign found, left empty"})
	}
	order := "all at once"
	if ordered && len(signers) > 1 {
		order = "one after another, in this order"
	}
	fields = append(fields, tool.ActionField{Label: "Order", Value: order})
	if req.Message != "" {
		fields = append(fields, tool.ActionField{Label: "Message", Value: req.Message})
	}
	closes := "never"
	if expires > 0 {
		closes = fmt.Sprintf("after %d days (%s)", expires, time.Now().In(c.Person.Location()).AddDate(0, 0, expires).Format("Mon 2 Jan 2006"))
	}
	fields = append(fields, tool.ActionField{Label: "Closes", Value: closes},
		tool.ActionField{Label: "Reminders", Value: fmt.Sprintf("every %d days to those who have not signed", defaultRemind)})
	c.Args["ordered"], c.Args["expires_days"] = ordered, float64(expires)
	return n, req, fields, nil
}

// signer checks one signer: a Hearth account by user name (who signs in
// with it), or a name and an address (a code by mail when this server
// sends mail, else the link alone), and says how they are told.
func (m module) signer(ctx context.Context, a tool.Args, codes bool) (signer, error) {
	if u := a.Str("username"); u != "" {
		acc, err := m.Users.ByUsername(ctx, u)
		if err != nil || acc.Disabled {
			return signer{}, tool.Refuse("no account is called " + u)
		}
		name := acc.DisplayName
		if name == "" {
			name = acc.Username
		}
		told := "told in Hearth (a notification)"
		if acc.Email != "" && codes {
			told += " and by mail"
		}
		return signer{in: signing.NewRequestSigner{Username: acc.Username, Verify: signing.VerifyAccount},
			shown: name + " (" + acc.Username + "), signs in with their account", told: told}, nil
	}
	name, email := a.Str("name"), a.Str("email")
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return signer{}, tool.Refuse("a signer is a Hearth user name, or a name and an email address; " + strconv.Quote(email) + " is not an address")
	}
	if name == "" {
		return signer{}, tool.Refuse("every signer needs a name")
	}
	if codes {
		return signer{in: signing.NewRequestSigner{Name: name, Email: email, Verify: signing.VerifyEmailCode},
			shown: name + " <" + email + ">, confirms with a code sent by mail", told: "told by mail, with their link"}, nil
	}
	return signer{in: signing.NewRequestSigner{Name: name, Email: email, Verify: signing.VerifyLink},
		shown: name + " <" + email + ">, signs through their link alone",
		told:  "not told: this server sends no mail; copy their link from the request and send it"}, nil
}

// signatureBlocks are the places found to sign, as blocks in reading
// order (page, then the block's number), each holding a signature: the
// date, name and other places of a block go with its signature.
func signatureBlocks(ss []pdfdetect.DetectedSuggestion) []block {
	type key struct{ page, block int }
	byKey := map[key]*block{}
	var keys []key
	for _, s := range ss {
		k := key{s.Page, s.Block}
		b, ok := byKey[k]
		if !ok {
			b = &block{page: s.Page}
			byKey[k] = b
			keys = append(keys, k)
		}
		b.places = append(b.places, s)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].page != keys[j].page {
			return keys[i].page < keys[j].page
		}
		return keys[i].block < keys[j].block
	})
	var out []block
	for _, k := range keys {
		b := byKey[k]
		if slices.ContainsFunc(b.places, func(s pdfdetect.DetectedSuggestion) bool { return s.Kind == pdfdetect.KindSignature }) {
			out = append(out, *b)
		}
	}
	return out
}

// box is a found place as the signing request takes it: at least 8
// points each way (the request's floor), grown about its middle.
func box(page int, r pdfdetect.Rect) signing.PageBox {
	b := signing.PageBox{Page: page, X: r[0], Y: r[1], W: r[2] - r[0], H: r[3] - r[1]}
	if b.W < 8 {
		b.X -= (8 - b.W) / 2
		b.W = 8
	}
	if b.H < 8 {
		b.Y -= (8 - b.H) / 2
		b.H = 8
	}
	b.X, b.Y = max(b.X, 0), max(b.Y, 0)
	return b
}

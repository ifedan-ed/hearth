package mail

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	"hearth/internal/extract"
	filesvc "hearth/internal/files"
	"hearth/internal/jmap"
	"hearth/internal/mailapp"
)

// The mail actions, offered on demand (tool.OnDemand): sending a new
// message, replying, forwarding (each with files from Files attached, the
// same way and under the same limit), and sorting messages (move,
// archive, trash, mark read or unread, flag). Each is a proposal the
// person sees whole (from, to, copies, subject, the full text,
// attachments by name, and who among the recipients is not in their
// contacts) and confirms with one click; nothing is sent or changed
// before that. The proposal
// is made again just before the confirmed run (tool.Runner.Act), from
// the same arguments, so what runs is what was shown.

// maxShown bounds a text shown on the confirmation card. The message
// itself is never cut: a longer one is sent whole, and the card says how
// much more there is.
const maxShown = 6000

// maxListed is how many messages a sorting proposal lists by subject.
const maxListed = 20

// Actions is the mail actions module.
func Actions(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "mail_actions", Tools: []*tool.Tool{m.send(), m.reply(), m.forward(), m.organise()},
		OnDemand: &tool.OnDemand{Summary: "send, reply to, forward, move, archive or mark mail",
			Hints: []string{"send", "reply", "respond", "forward", "archive", "unread", "flag", "mark"}}}
}

var sendAccess = tool.Access{Area: "mail", Check: "mailapp.Service as the person: a mailbox they connected, its own sending identity; attachments read through files.Service as the person"}

// shown is a message's text for the card: whole, or its start and how
// much more is sent.
func shown(s string) string {
	r := []rune(s)
	if len(r) <= maxShown {
		return s
	}
	return string(r[:maxShown]) + fmt.Sprintf("\n[... and %d more characters, sent as written]", len(r)-maxShown)
}

// recipients reads and checks a call's to, cc and bcc.
func recipients(c *tool.Call, needTo bool) (to, cc, bcc []jmap.Address, err error) {
	if to, err = parseAddrs(c.Args.Strs("to")); err != nil {
		return nil, nil, nil, tool.Refuse("to has an address that is not valid")
	}
	if needTo && len(to) == 0 {
		return nil, nil, nil, tool.Refuse("to needs at least one valid address")
	}
	if cc, err = parseAddrs(c.Args.Strs("cc")); err != nil {
		return nil, nil, nil, tool.Refuse("cc has an address that is not valid")
	}
	if bcc, err = parseAddrs(c.Args.Strs("bcc")); err != nil {
		return nil, nil, nil, tool.Refuse("bcc has an address that is not valid")
	}
	return to, cc, bcc, nil
}

// header is the common start of a sending proposal: from, to, copies,
// subject, and a line naming recipients who are not in the person's
// contacts (the usual sign of a mistyped address).
func (m module) header(ctx context.Context, c *tool.Call, from mailapp.Sender, to, cc, bcc []jmap.Address, subject string) ([]tool.ActionField, error) {
	fields := []tool.ActionField{{Label: "From", Value: addrs([]jmap.Address{{Name: from.Identity.Name, Email: from.Identity.Email}})},
		{Label: "To", Value: addrs(to)}}
	if len(cc) > 0 {
		fields = append(fields, tool.ActionField{Label: "Cc", Value: addrs(cc)})
	}
	if len(bcc) > 0 {
		fields = append(fields, tool.ActionField{Label: "Bcc", Value: addrs(bcc)})
	}
	var all []string
	for _, l := range [][]jmap.Address{to, cc, bcc} {
		for _, a := range l {
			all = append(all, a.Email)
		}
	}
	// Who is a stranger is read from the person's contacts: not while
	// they keep the Copilot out of them (the card then has no such line).
	var strangers []string
	if !c.Off(tool.AreaCalendar) {
		known, err := m.Mail.KnownSenders(ctx, c.Person.Mail, all)
		if err != nil {
			return nil, err
		}
		for _, e := range all {
			if !known[strings.ToLower(e)] && !slices.Contains(strangers, e) {
				strangers = append(strangers, e)
			}
		}
	}
	if len(strangers) > 0 {
		fields = append(fields, tool.ActionField{Label: "Not in your contacts", Value: strings.Join(strangers, ", ")})
	}
	return append(fields, tool.ActionField{Label: "Subject", Value: subject}), nil
}

// attachParam is the attachments argument, one shape on every tool that
// sends (send_mail, reply_mail, forward_mail): a model that knows one
// knows them all, and none is chosen for being the only one that carries
// files.
const attachParam = `"attachments":{"type":"array","items":{"type":"string"},"description":"Paths in their files, sent as attachments"}`

// attachments checks files from Files to send: each one the person's to
// read, a file, outside folders encrypted end to end. Paths are cleaned
// and written back. Which go attached and which as share links is
// plan's to say: never a refusal for size.
func (m module) attachments(ctx context.Context, c *tool.Call) ([]filesvc.Node, error) {
	var out []filesvc.Node
	var clean []string
	for _, p := range c.Args.Strs("attachments") {
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		p = path.Clean(p)
		n, err := m.Files.Stat(ctx, c.Person.Files, p)
		if err != nil {
			return nil, tool.Refuse("no file " + p + " in your files")
		}
		if n.IsDir {
			return nil, tool.Refuse(p + " is a folder; share it with a link instead")
		}
		cr, err := m.Files.CryptOf(ctx, c.Person.Files, p)
		if err != nil {
			return nil, err
		}
		if cr != nil && cr.Mode == filesvc.CryptE2EE {
			return nil, tool.Refuse(p + " is in a folder encrypted end to end; only its members' devices can read it")
		}
		out = append(out, n)
		clean = append(clean, p)
	}
	if len(clean) > 0 {
		c.Args["attachments"] = anyList(clean)
	} else {
		delete(c.Args, "attachments")
	}
	return out, nil
}

// outgoing is a message's files from Files as it goes: those attached and
// those sent as read-only share links.
type outgoing struct {
	attach, link []filesvc.Node
}

// plan splits the files by mailapp's one rule (LinkPlan: above the lower
// of the deployment's threshold and the limits the sending server
// states, the web composer's rule too), after carried, the bytes the
// message carries already (a forward's own attachments).
func (m module) plan(ctx context.Context, c *tool.Call, acct, carried int64, files []filesvc.Node) (outgoing, error) {
	var out outgoing
	if len(files) == 0 {
		return out, nil
	}
	sizes := make([]int64, len(files))
	for i, f := range files {
		sizes[i] = f.Size
	}
	asLink, err := m.Mail.PlanLinks(ctx, c.Person.Mail, acct, carried, sizes)
	if err != nil {
		return out, err
	}
	for i, f := range files {
		if asLink[i] {
			out.link = append(out.link, f)
		} else {
			out.attach = append(out.attach, f)
		}
	}
	return out, nil
}

// planned checks the call's files again and plans them: at Run, as the
// files or the server's limits may have changed since the card.
func (m module) planned(ctx context.Context, c *tool.Call, acct, carried int64) (outgoing, error) {
	files, err := m.attachments(ctx, c)
	if err != nil {
		return outgoing{}, err
	}
	return m.plan(ctx, c, acct, carried, files)
}

// links makes a read-only share link to each file planned as a link, for
// the message's text (mailapp.LinksText). The files were found through
// the call's person (attachments), who cannot reach what the person
// keeps the Copilot out of.
func (m module) links(ctx context.Context, c *tool.Call, files []filesvc.Node) (string, error) {
	var out []mailapp.FileLink
	for _, f := range files {
		l, err := m.Mail.ShareLink(ctx, c.Person.Mail, f.Path)
		if err != nil {
			return "", err
		}
		out = append(out, l)
	}
	return mailapp.LinksText(out), nil
}

func anyList(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func (m module) send() *tool.Tool {
	return &tool.Tool{
		Name:  "send_mail",
		Areas: tool.Areas{tool.AreaMail: tool.Whole, tool.AreaFiles: tool.Part, tool.AreaCalendar: tool.Part},
		Title: "Send a message",
		Kind:  tool.Action,
		Description: "Send a new message from the person's mailbox: one that answers no earlier message. " +
			"An answer to a message, with or without files attached, is reply_mail (it stays in the conversation); to pass one on, forward_mail.",
		Params: `{"type":"object","properties":{"to":{"type":"array","items":{"type":"string"}},"cc":{"type":"array","items":{"type":"string"}},` +
			`"bcc":{"type":"array","items":{"type":"string"}},"subject":{"type":"string"},"body":{"type":"string","description":"Plain text"},` +
			attachParam + `,"account":{"type":"integer"}},"required":["to","subject","body"]}`,
		Access: sendAccess, Needs: m.on,
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Sending " + strconv.Quote(a.Str("subject")) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			acct, err := m.account(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			to, cc, bcc, err := recipients(c, true)
			if err != nil {
				return tool.Proposal{}, err
			}
			if strings.TrimSpace(c.Args.Raw("body")) == "" {
				return tool.Proposal{}, tool.Refuse("the message is empty")
			}
			files, err := m.attachments(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			og, err := m.plan(ctx, c, acct.ID, 0, files)
			if err != nil {
				return tool.Proposal{}, err
			}
			from, err := m.Mail.SenderOf(ctx, c.Person.Mail, acct.ID)
			if err != nil {
				return tool.Proposal{}, err
			}
			fields, err := m.header(ctx, c, from, to, cc, bcc, c.Args.Str("subject"))
			if err != nil {
				return tool.Proposal{}, err
			}
			fields = append(fields, tool.ActionField{Label: "Message", Value: shown(c.Args.Raw("body"))})
			fields = attachedField(fields, nil, og)
			return tool.Proposal{Summary: "Send " + strconv.Quote(c.Args.Str("subject")) + " to " + addrs(to), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			acct := c.Args.Num("account")
			to, cc, bcc, _ := recipients(c, true)
			out := mailapp.Outgoing{To: to, Cc: cc, Bcc: bcc, Subject: c.Args.Str("subject"), Text: c.Args.Raw("body")}
			og, err := m.planned(ctx, c, acct, 0)
			if err != nil {
				return tool.Result{}, err
			}
			if out.Attach, err = m.attachAll(ctx, c, acct, og.attach); err != nil {
				return tool.Result{}, err
			}
			block, err := m.links(ctx, c, og.link)
			if err != nil {
				return tool.Result{}, err
			}
			out.Text += block
			id, err := m.Mail.SendMail(ctx, c.Person.Mail, acct, out)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: "Done: sent to " + addrs(to) + ".", Note: "sent", Link: Link(acct, id)}, nil
		},
	}
}

// attach makes one file a blob of the sending account, read through
// Files as the call's person (c.Person.Files), who cannot reach what the
// person keeps the Copilot out of: never through mail's own Files user
// (mailapp.User carries no such rule), so the send keeps out of a hidden
// file by itself, not only because Propose ran again before it.
func (m module) attach(ctx context.Context, c *tool.Call, acct int64, p string) (mailapp.Attached, error) {
	rc, n, err := m.Files.Read(ctx, c.Person.Files, p, 0, -1)
	if err != nil {
		return mailapp.Attached{}, err
	}
	defer rc.Close()
	// "": the person's own mailbox; the Copilot never works in a group
	// mailbox (mailapp groups.go, TestGroupMailboxesStayOut).
	return m.Mail.AttachRead(ctx, c.Person.Mail, acct, "", n, rc)
}

// attachAll makes every file planned as an attachment a blob of the
// sending account, in their order.
func (m module) attachAll(ctx context.Context, c *tool.Call, acct int64, files []filesvc.Node) ([]jmap.BodyPart, error) {
	var out []jmap.BodyPart
	for _, f := range files {
		at, err := m.attach(ctx, c, acct, f.Path)
		if err != nil {
			return nil, err
		}
		out = append(out, jmap.BodyPart{BlobID: at.BlobID, Type: at.Type, Name: at.Name, Size: at.Size})
	}
	return out, nil
}

// attachedField adds the card's Attachments line, the same on every
// sending card: by name, what the message already carries (a forward's
// own attachments), then the files from Files attached; and a Links line
// for the files that go as share links. No line for what there is none
// of.
func attachedField(fields []tool.ActionField, carried []jmap.BodyPart, og outgoing) []tool.ActionField {
	var n []string
	for _, a := range carried {
		n = append(n, a.Name)
	}
	for _, f := range og.attach {
		n = append(n, f.Name)
	}
	if len(n) > 0 {
		fields = append(fields, tool.ActionField{Label: "Attachments", Value: strings.Join(n, ", ")})
	}
	if len(og.link) > 0 {
		var l []string
		for _, f := range og.link {
			l = append(l, f.Name)
		}
		fields = append(fields, tool.ActionField{Label: "Links", Value: strings.Join(l, ", ") + " (too big for mail: sent as share links)"})
	}
	return fields
}

// size is what the attachments a message already carries weigh together.
func size(parts []jmap.BodyPart) int64 {
	var n int64
	for _, p := range parts {
		n += p.Size
	}
	return n
}

// prefixed is a subject with "Re: " or "Fwd: " in front, once.
func prefixed(prefix, subject string) string {
	low := strings.ToLower(strings.TrimSpace(subject))
	if strings.HasPrefix(low, strings.ToLower(prefix)) {
		return subject
	}
	return prefix + " " + subject
}

// quoted is the original under a reply: "On <date>, <who> wrote:" and
// its lines marked with "> ".
func quoted(o mailapp.Original, z *time.Location) string {
	text := o.Text
	if o.HTML {
		text = extract.HTMLText(text)
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return fmt.Sprintf("On %s, %s wrote:\n%s", date(o.ReceivedAt, z), addrs(o.From), strings.Join(lines, "\n"))
}

// replyTo are a reply's recipients: the original's Reply-To, else its
// sender; and for a reply to all, everyone else it went to, less the
// person's own addresses and anyone named twice.
func replyTo(o mailapp.Original, own map[string]bool, all bool) (to, cc []jmap.Address) {
	seen := map[string]bool{}
	add := func(into *[]jmap.Address, list []jmap.Address) {
		for _, a := range list {
			e := strings.ToLower(a.Email)
			if e == "" || own[e] || seen[e] {
				continue
			}
			seen[e] = true
			*into = append(*into, a)
		}
	}
	if len(o.ReplyTo) > 0 {
		add(&to, o.ReplyTo)
	} else {
		add(&to, o.From)
	}
	if all {
		add(&to, o.To)
		add(&cc, o.Cc)
	}
	if len(to) == 0 && len(o.To) > 0 {
		// A reply to one's own message goes to whom it went to.
		to = o.To
	}
	return to, cc
}

func (m module) reply() *tool.Tool {
	return &tool.Tool{
		Name:  "reply_mail",
		Areas: tool.Areas{tool.AreaMail: tool.Whole, tool.AreaFiles: tool.Part, tool.AreaCalendar: tool.Part},
		Title: "Reply to a message",
		Kind:  tool.Action,
		Description: "Reply to a message of the person's (account and id from a search): every answer to a message goes through this, " +
			"with or without files attached. It stays in the message's conversation, with the original quoted below. " +
			"all: reply to everyone it went to.",
		Params: `{"type":"object","properties":{"account":{"type":"integer"},"id":{"type":"string"},"body":{"type":"string","description":"Plain text, without the quote"},` +
			`"all":{"type":"boolean"},"cc":{"type":"array","items":{"type":"string"}},` + attachParam + `},"required":["account","id","body"]}`,
		Access: sendAccess, Needs: m.on,
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(tool.Args) string { return "Replying" },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			o, from, to, cc, err := m.replyParts(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			files, err := m.attachments(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			og, err := m.plan(ctx, c, o.Account, 0, files)
			if err != nil {
				return tool.Proposal{}, err
			}
			subject := prefixed("Re:", o.Subject)
			fields, err := m.header(ctx, c, from, to, cc, nil, subject)
			if err != nil {
				return tool.Proposal{}, err
			}
			fields = append(fields,
				tool.ActionField{Label: "Message", Value: shown(c.Args.Raw("body"))},
				tool.ActionField{Label: "Below it", Value: fmt.Sprintf("the message from %s of %s, quoted", addrs(o.From), date(o.ReceivedAt, c.Person.Location()))})
			fields = attachedField(fields, nil, og)
			return tool.Proposal{Summary: "Reply to " + addrs(to) + ": " + strconv.Quote(subject), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			o, _, to, cc, err := m.replyParts(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			og, err := m.planned(ctx, c, o.Account, 0)
			if err != nil {
				return tool.Result{}, err
			}
			attach, err := m.attachAll(ctx, c, o.Account, og.attach)
			if err != nil {
				return tool.Result{}, err
			}
			block, err := m.links(ctx, c, og.link)
			if err != nil {
				return tool.Result{}, err
			}
			refs := append(slices.Clone(o.References), o.MessageID...)
			id, err := m.Mail.SendMail(ctx, c.Person.Mail, o.Account, mailapp.Outgoing{To: to, Cc: cc, Subject: prefixed("Re:", o.Subject),
				Text:   strings.TrimRight(c.Args.Raw("body"), "\n") + block + "\n\n" + quoted(o, c.Person.Location()),
				Attach: attach, InReplyTo: o.MessageID, References: refs})
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: "Done: replied to " + addrs(to) + ".", Note: "sent", Link: Link(o.Account, id)}, nil
		},
	}
}

// replyParts are what a reply is made of: the original, the sender, and
// the recipients (the original's and any copies the call adds).
func (m module) replyParts(ctx context.Context, c *tool.Call) (mailapp.Original, mailapp.Sender, []jmap.Address, []jmap.Address, error) {
	o, from, err := m.original(ctx, c)
	if err != nil {
		return o, from, nil, nil, err
	}
	if strings.TrimSpace(c.Args.Raw("body")) == "" {
		return o, from, nil, nil, tool.Refuse("the reply is empty")
	}
	to, cc := replyTo(o, from.Own, c.Args.Bool("all"))
	if len(to) == 0 {
		return o, from, nil, nil, tool.Refuse("the message names nobody to reply to")
	}
	extra, err := parseAddrs(c.Args.Strs("cc"))
	if err != nil {
		return o, from, nil, nil, tool.Refuse("cc has an address that is not valid")
	}
	return o, from, to, append(cc, extra...), nil
}

// original is the message a reply or forward is about, and who it goes
// out as; the account must be one of the person's.
func (m module) original(ctx context.Context, c *tool.Call) (mailapp.Original, mailapp.Sender, error) {
	acct, err := m.account(ctx, c)
	if err != nil {
		return mailapp.Original{}, mailapp.Sender{}, err
	}
	if c.Args.Str("id") == "" {
		return mailapp.Original{}, mailapp.Sender{}, tool.Refuse("id names no message")
	}
	o, err := m.Mail.Original(ctx, c.Person.Mail, acct.ID, c.Args.Str("id"))
	if err != nil {
		return o, mailapp.Sender{}, err
	}
	from, err := m.Mail.SenderOf(ctx, c.Person.Mail, acct.ID)
	return o, from, err
}

// forwarded is the original as a forward carries it, under the person's
// own words.
func forwarded(o mailapp.Original, z *time.Location) string {
	text := o.Text
	if o.HTML {
		text = extract.HTMLText(text)
	}
	head := "---------- Forwarded message ----------\nFrom: " + addrs(o.From) + "\nDate: " + date(o.ReceivedAt, z) +
		"\nSubject: " + o.Subject + "\nTo: " + addrs(o.To) + "\n"
	if len(o.Cc) > 0 {
		head += "Cc: " + addrs(o.Cc) + "\n"
	}
	return head + "\n" + strings.TrimSpace(text)
}

func (m module) forward() *tool.Tool {
	return &tool.Tool{
		Name:        "forward_mail",
		Areas:       tool.Areas{tool.AreaMail: tool.Whole, tool.AreaFiles: tool.Part, tool.AreaCalendar: tool.Part},
		Title:       "Forward a message",
		Kind:        tool.Action,
		Description: "Forward a message of the person's (account and id from a search) with its attachments, with their words above it. attachments: more files to send with it.",
		Params: `{"type":"object","properties":{"account":{"type":"integer"},"id":{"type":"string"},"to":{"type":"array","items":{"type":"string"}},` +
			`"cc":{"type":"array","items":{"type":"string"}},"body":{"type":"string","description":"Their words above the forwarded message"},` + attachParam + `},"required":["account","id","to"]}`,
		Access: sendAccess, Needs: m.on,
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(tool.Args) string { return "Forwarding" },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			o, from, err := m.original(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			to, cc, _, err := recipients(c, true)
			if err != nil {
				return tool.Proposal{}, err
			}
			files, err := m.attachments(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			og, err := m.plan(ctx, c, o.Account, size(o.Attachments), files)
			if err != nil {
				return tool.Proposal{}, err
			}
			subject := prefixed("Fwd:", o.Subject)
			fields, err := m.header(ctx, c, from, to, cc, nil, subject)
			if err != nil {
				return tool.Proposal{}, err
			}
			if body := c.Args.Raw("body"); strings.TrimSpace(body) != "" {
				fields = append(fields, tool.ActionField{Label: "Message", Value: shown(body)})
			}
			fields = append(fields, tool.ActionField{Label: "Forwarded", Value: fmt.Sprintf("%q from %s of %s", o.Subject, addrs(o.From), date(o.ReceivedAt, c.Person.Location()))})
			fields = attachedField(fields, o.Attachments, og)
			return tool.Proposal{Summary: "Forward " + strconv.Quote(o.Subject) + " to " + addrs(to), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			o, _, err := m.original(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			to, cc, _, _ := recipients(c, true)
			og, err := m.planned(ctx, c, o.Account, size(o.Attachments))
			if err != nil {
				return tool.Result{}, err
			}
			block, err := m.links(ctx, c, og.link)
			if err != nil {
				return tool.Result{}, err
			}
			text := forwarded(o, c.Person.Location())
			if body := strings.TrimRight(c.Args.Raw("body"), "\n") + block; strings.TrimSpace(body) != "" {
				text = strings.TrimLeft(body, "\n") + "\n\n" + text
			}
			// The original's attachments first (the blobs they are), then the
			// files added from Files.
			added, err := m.attachAll(ctx, c, o.Account, og.attach)
			if err != nil {
				return tool.Result{}, err
			}
			id, err := m.Mail.SendMail(ctx, c.Person.Mail, o.Account, mailapp.Outgoing{To: to, Cc: cc, Subject: prefixed("Fwd:", o.Subject),
				Text: text, Attach: append(slices.Clone(o.Attachments), added...), References: append(slices.Clone(o.References), o.MessageID...)})
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: "Done: forwarded to " + addrs(to) + ".", Note: "sent", Link: Link(o.Account, id)}, nil
		},
	}
}

// opWords say what a sorting does, for the card.
var opWords = map[string]string{
	mailapp.SortMove: "Move", mailapp.SortArchive: "Archive", mailapp.SortTrash: "Move to the trash",
	mailapp.SortRead: "Mark as read", mailapp.SortUnread: "Mark as unread", mailapp.SortFlag: "Flag", mailapp.SortUnflag: "Remove the flag from",
}

func (m module) organise() *tool.Tool {
	ops := `"` + strings.Join(mailapp.SortOps, `","`) + `"`
	return &tool.Tool{
		Name:        "organise_mail",
		Areas:       tool.Areas{tool.AreaMail: tool.Whole, tool.AreaFiles: tool.Never, tool.AreaCalendar: tool.Never},
		Title:       "Sort messages",
		Kind:        tool.Action,
		Description: "Move, archive, trash, mark read or unread, or flag messages of one mailbox (ids from a search). folder: where move puts them.",
		Params: `{"type":"object","properties":{"account":{"type":"integer"},"ids":{"type":"array","items":{"type":"string"}},` +
			`"op":{"type":"string","enum":[` + ops + `]},"folder":{"type":"string"}},"required":["account","ids","op"]}`,
		Access: tool.Access{Area: "mail", Check: "mailapp.Service as the person: messages of a mailbox they connected"},
		Needs:  m.on,
		// Changes what a search in the same step would read.
		Timeout: 30 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Sorting " + tool.Count(len(a.Strs("ids")), "message") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			acct, err := m.account(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			op := c.Args.Str("op")
			words, ok := opWords[op]
			if !ok {
				return tool.Proposal{}, tool.Refuse("op must be one of " + strings.Join(mailapp.SortOps, ", "))
			}
			ids := c.Args.Strs("ids")
			if len(ids) == 0 {
				return tool.Proposal{}, tool.Refuse("ids names no message")
			}
			if len(ids) > 500 {
				return tool.Proposal{}, tool.Refuse("at most 500 messages at once")
			}
			found, err := m.Mail.Headlines(ctx, c.Person.Mail, acct.ID, ids)
			if err != nil {
				return tool.Proposal{}, err
			}
			if len(found) != len(ids) {
				return tool.Proposal{}, tool.Refuse(fmt.Sprintf("%d of these messages are not in this mailbox", len(ids)-len(found)))
			}
			fields := []tool.ActionField{{Label: "Mailbox", Value: acct.Username}}
			if op == mailapp.SortMove {
				box, err := m.folder(ctx, c, acct.ID)
				if err != nil {
					return tool.Proposal{}, err
				}
				c.Args["to"] = box.ID
				fields = append(fields, tool.ActionField{Label: "To the folder", Value: box.Name})
			} else {
				delete(c.Args, "to")
			}
			var lines []string
			for i, e := range found {
				if i == maxListed {
					lines = append(lines, fmt.Sprintf("... and %d more", len(found)-maxListed))
					break
				}
				from := ""
				if len(e.From) > 0 {
					from = addrs(e.From[:1]) + ", "
				}
				subject := e.Subject
				if subject == "" {
					subject = "(no subject)"
				}
				lines = append(lines, subject+" ("+from+date(e.ReceivedAt, c.Person.Location())+")")
			}
			fields = append(fields, tool.ActionField{Label: tool.Count(len(found), "message"), Value: strings.Join(lines, "\n")})
			return tool.Proposal{Summary: words + " " + tool.Count(len(found), "message"), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			ids := c.Args.Strs("ids")
			if err := m.Mail.Organise(ctx, c.Person.Mail, c.Args.Num("account"), ids, c.Args.Str("op"), c.Args.Str("to")); err != nil {
				return tool.Result{}, err
			}
			done := strings.ToLower(opWords[c.Args.Str("op")][:1]) + opWords[c.Args.Str("op")][1:]
			return tool.Result{Text: "Done: " + done + " " + tool.Count(len(ids), "message") + ".", Note: "done"}, nil
		},
	}
}

// folder is the folder a move names: by its name (any case), its path
// with "/", or its role ("archive"); a name two folders share is refused
// with their paths, so the model can say which.
func (m module) folder(ctx context.Context, c *tool.Call, account int64) (jmap.Mailbox, error) {
	want := strings.ToLower(strings.Trim(c.Args.Str("folder"), "/ "))
	if want == "" {
		return jmap.Mailbox{}, tool.Refuse("folder names no folder to move to")
	}
	boxes, err := m.Mail.Mailboxes(ctx, c.Person.Mail, account)
	if err != nil {
		return jmap.Mailbox{}, err
	}
	byID := map[string]jmap.Mailbox{}
	for _, b := range boxes {
		byID[b.ID] = b
	}
	pathOf := func(b jmap.Mailbox) string {
		p := b.Name
		for seen := 0; b.ParentID != "" && seen < 32; seen++ {
			b = byID[b.ParentID]
			p = b.Name + "/" + p
		}
		return p
	}
	var hits []jmap.Mailbox
	for _, b := range boxes {
		if strings.ToLower(pathOf(b)) == want || strings.ToLower(b.Name) == want || strings.ToLower(b.Role) == want {
			hits = append(hits, b)
		}
	}
	switch len(hits) {
	case 1:
		hits[0].Name = pathOf(hits[0])
		return hits[0], nil
	case 0:
		var all []string
		for _, b := range boxes {
			all = append(all, pathOf(b))
		}
		slices.Sort(all)
		return jmap.Mailbox{}, tool.Refuse("no folder " + strconv.Quote(c.Args.Str("folder")) + "; the folders are " + strings.Join(all, ", "))
	}
	var paths []string
	for _, b := range hits {
		paths = append(paths, pathOf(b))
	}
	return jmap.Mailbox{}, tool.Refuse("several folders are called that: " + strings.Join(paths, ", "))
}

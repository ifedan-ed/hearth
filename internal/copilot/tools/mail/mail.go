// Package mail is the Copilot's Mail modules: search the person's mail
// (each mailbox's own search and, where they switched it on, search by
// meaning, fused as the search box does), read one message, and save a
// draft once they say yes (Module, always offered); and, offered on
// demand (Actions, actions.go), send, reply, forward and sort mail, each
// only after the person confirmed the proposal showing all of it.
//
// Every call goes through mailapp.Service as the person: only mailboxes
// they connected themselves are searched or read. Without a mail service
// (a server set up without Mail) the tools are not offered.
package mail

import (
	"context"
	"fmt"
	netmail "net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	"hearth/internal/extract"
	filesvc "hearth/internal/files"
	"hearth/internal/jmap"
	"hearth/internal/mailapp"
)

// Deps is what the modules work with (Mail nil: no mail tools offered).
// Files reads the files a message attaches, as the person.
type Deps struct {
	Mail  *mailapp.Service
	Files *filesvc.Service
}

// readSize bounds a message's text for the model, as a file's part.
const readSize = 12000

var access = tool.Access{Area: "mail", Check: "mailapp.Service as the person: only the mailboxes they connected"}

type module struct{ Deps }

// Module is the Mail tools.
func Module(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "mail", Tools: []*tool.Tool{m.search(), m.read(), m.draft()}}
}

func (m module) on() bool { return m.Mail != nil }

// Link is where a message opens in the web app.
func Link(account int64, emailID string) string {
	return "/mail?open=" + strconv.FormatInt(account, 10) + ":" + url.QueryEscape(emailID)
}

func addrs(list []jmap.Address) string {
	var out []string
	for _, a := range list {
		if a.Name != "" {
			out = append(out, a.Name+" <"+a.Email+">")
		} else {
			out = append(out, a.Email)
		}
	}
	return strings.Join(out, ", ")
}

// date is a message's time in the person's zone.
func date(s string, z *time.Location) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.In(z).Format("2006-01-02 15:04")
}

// cite numbers a message and writes its line.
func cite(ctx context.Context, c *tool.Call, account int64, id, subject, from, received string) (string, error) {
	if subject == "" {
		subject = "(no subject)"
	}
	when := date(received, c.Person.Location())
	n, err := c.Sources.Number(ctx, "mail", strconv.FormatInt(account, 10)+":"+id, subject, Link(account, id), from+" · "+when)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("[%d] %s (mail from %s, %s; account %d, id %s)", n, subject, from, when, account, id), nil
}

func (m module) search() *tool.Tool {
	return &tool.Tool{
		Name:        "search_mail",
		Areas:       tool.Areas{tool.AreaMail: tool.Whole, tool.AreaFiles: tool.Never, tool.AreaCalendar: tool.Never},
		Title:       "Search mail",
		Description: "Search the person's mail in all their mailboxes (words, and meaning where switched on), the files attached to it included. Returns numbered sources with account and id for read_mail. Only for a question about their mail.",
		Params:      `{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`,
		Access:      access, Cites: []string{"mail"}, Parallel: true, Needs: m.on,
		// Each mailbox is asked over the network.
		Timeout: 30 * time.Second, MaxResult: 8000,
		Label: func(a tool.Args) string { return "Searching mail for " + a.Str("query") },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			q := c.Args.Str("query")
			if q == "" {
				return tool.Result{}, tool.Refuse("query is empty")
			}
			found, err := m.Mail.SearchMail(ctx, c.Person.Mail, q, 10)
			if err != nil {
				return tool.Result{}, err
			}
			var lines []string
			for _, msg := range found {
				from := ""
				if msg.From != nil {
					from = addrs([]jmap.Address{*msg.From})
				}
				line, err := cite(ctx, c, msg.Account, msg.EmailID, msg.Subject, from, msg.ReceivedAt)
				if err != nil {
					return tool.Result{}, err
				}
				if len(msg.Files) > 0 {
					line += "\n    Attachments: " + tool.OneLine(strings.Join(msg.Files, ", "), 300)
				}
				lines = append(lines, line+"\n    "+tool.OneLine(msg.Preview, 200))
			}
			if len(lines) == 0 {
				return tool.Result{Text: "No mail found for " + strconv.Quote(q) + ".", Note: "nothing found"}, nil
			}
			return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(len(lines), "found")}, nil
		},
	}
}

func (m module) read() *tool.Tool {
	return &tool.Tool{
		Name:        "read_mail",
		Areas:       tool.Areas{tool.AreaMail: tool.Whole, tool.AreaFiles: tool.Never, tool.AreaCalendar: tool.Never},
		Title:       "Read a message",
		Description: "Read one message of the person's mail, by the account and id a search gave. " +
			"attachment: the name of a file it carries, to read that file's text instead.",
		Params:      `{"type":"object","properties":{"account":{"type":"integer"},"id":{"type":"string"},"attachment":{"type":"string","description":"An attached file's name"}},"required":["account","id"]}`,
		Access:      access, Cites: []string{"mail"}, Parallel: true, Needs: m.on,
		Timeout: 30 * time.Second, MaxResult: readSize + 2000,
		Label: func(tool.Args) string { return "Reading a message" },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			msg, err := m.Mail.ReadMail(ctx, c.Person.Mail, c.Args.Num("account"), c.Args.Str("id"))
			if err != nil {
				return tool.Result{}, err
			}
			line, err := cite(ctx, c, msg.Account, msg.EmailID, msg.Subject, addrs(msg.From), msg.ReceivedAt)
			if err != nil {
				return tool.Result{}, err
			}
			if name := c.Args.Str("attachment"); name != "" {
				text, err := m.file(ctx, c, msg, name)
				return tool.Result{Text: line + "\n" + text, Note: tool.OneLine(name, 60)}, err
			}
			text := msg.Text
			if msg.HTML {
				text = extract.HTMLText(text)
			}
			var b strings.Builder
			b.WriteString(line + "\nTo: " + addrs(msg.To) + "\n")
			if len(msg.Cc) > 0 {
				b.WriteString("Cc: " + addrs(msg.Cc) + "\n")
			}
			if len(msg.Attachments) > 0 {
				b.WriteString("Attachments: " + strings.Join(msg.Attachments, ", ") + "\n")
			}
			b.WriteString("\n" + tool.Clip(strings.TrimSpace(text), readSize))
			return tool.Result{Text: b.String(), Note: tool.OneLine(msg.Subject, 60)}, nil
		},
	}
}

// file is the text of a file a message carries, as the index read it, or
// why there is none: said plainly, so a picture nobody read is never
// taken for one with nothing in it.
func (m module) file(ctx context.Context, c *tool.Call, msg mailapp.MailText, name string) (string, error) {
	files, err := m.Mail.MailFiles(ctx, c.Person.Mail, msg.Account, msg.EmailID)
	if err != nil {
		return "", err
	}
	for _, f := range files {
		if !strings.EqualFold(f.Name, name) {
			continue
		}
		switch {
		case f.Text != "":
			return "Attachment " + f.Name + ":\n\n" + tool.Clip(f.Text, readSize), nil
		case f.State == "waiting":
			return "Attachment " + f.Name + " is a picture or a scan whose words have not been read; what it shows is not known.", nil
		}
		return "No text was found in the attachment " + f.Name + ".", nil
	}
	for _, n := range msg.Attachments {
		if strings.EqualFold(n, name) {
			return "The message carries " + n + ", but its text has not been read.", nil
		}
	}
	return "", tool.Refuse("the message carries no file of that name; its files: " + strings.Join(msg.Attachments, ", "))
}

func (m module) draft() *tool.Tool {
	return &tool.Tool{
		Name:  "draft_mail",
		Areas: tool.Areas{tool.AreaMail: tool.Whole, tool.AreaFiles: tool.Never, tool.AreaCalendar: tool.Never},
		Title: "Save a draft",
		Kind:  tool.Action,
		// Never a step towards sending: a draft saved before a send stays
		// in Drafts beside the sent message, for the person to clear away.
		Description: "Save a draft in the person's Drafts folder for them to check and send themselves: only when they ask for a draft. " +
			"It is never sent by you, and is no step towards sending: to send, reply or forward, load mail_actions.",
		Params: `{"type":"object","properties":{"to":{"type":"array","items":{"type":"string"},"description":"Addresses"},` +
			`"cc":{"type":"array","items":{"type":"string"}},"subject":{"type":"string"},"body":{"type":"string","description":"Plain text"},` +
			`"account":{"type":"integer","description":"Which mailbox (an account number); leave out for the first"}},"required":["to","subject","body"]}`,
		Access:  tool.Access{Area: "mail", Check: "mailapp.Service as the person: a mailbox they connected; saved to its Drafts, never sent"},
		Needs:   m.on,
		Timeout: 30 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Drafting " + strconv.Quote(a.Str("subject")) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			acct, err := m.account(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			to, err := parseAddrs(c.Args.Strs("to"))
			if err != nil || len(to) == 0 {
				return tool.Proposal{}, tool.Refuse("to needs at least one valid address")
			}
			cc, err := parseAddrs(c.Args.Strs("cc"))
			if err != nil {
				return tool.Proposal{}, tool.Refuse("cc has an address that is not valid")
			}
			fields := []tool.ActionField{{Label: "From", Value: acct.Username}, {Label: "To", Value: strings.Join(c.Args.Strs("to"), ", ")}}
			if len(cc) > 0 {
				fields = append(fields, tool.ActionField{Label: "Cc", Value: strings.Join(c.Args.Strs("cc"), ", ")})
			}
			fields = append(fields, tool.ActionField{Label: "Subject", Value: c.Args.Str("subject")}, tool.ActionField{Label: "Message", Value: tool.Clip(c.Args.Raw("body"), 4000)})
			return tool.Proposal{Summary: "Save a draft to " + strings.Join(c.Args.Strs("to"), ", "), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			to, _ := parseAddrs(c.Args.Strs("to"))
			cc, _ := parseAddrs(c.Args.Strs("cc"))
			acct := c.Args.Num("account")
			id, err := m.Mail.SaveDraft(ctx, c.Person.Mail, acct, mailapp.Draft{To: to, Cc: cc, Subject: c.Args.Str("subject"), Text: c.Args.Raw("body")})
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: "Done: the draft is in Drafts, not sent.", Note: "draft saved", Link: Link(acct, id)}, nil
		},
	}
}

// account is the mailbox a call names ("account", one of the person's),
// or their first when it names none; the choice is written back to the
// arguments, so the confirmed run uses the mailbox the person saw.
func (m module) account(ctx context.Context, c *tool.Call) (mailapp.MailAccount, error) {
	accts, err := m.Mail.Accounts(ctx, c.Person.Mail)
	if err != nil {
		return mailapp.MailAccount{}, err
	}
	if len(accts) == 0 {
		return mailapp.MailAccount{}, tool.Refuse("the person has no mailbox in Hearth")
	}
	acct := accts[0]
	if want := c.Args.Num("account"); want != 0 {
		found := false
		for _, a := range accts {
			if a.ID == want {
				acct, found = a, true
			}
		}
		if !found {
			return mailapp.MailAccount{}, tool.Refuse("no such mailbox")
		}
	}
	c.Args["account"] = float64(acct.ID)
	return acct, nil
}

// parseAddrs reads "Name <a@b>" or "a@b" each.
func parseAddrs(in []string) ([]jmap.Address, error) {
	out := []jmap.Address{}
	for _, s := range in {
		a, err := netmail.ParseAddress(s)
		if err != nil {
			return nil, err
		}
		out = append(out, jmap.Address{Name: a.Name, Email: a.Address})
	}
	return out, nil
}

package load

import (
	"bytes"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"hearth/scripts/copilot-eval/corpus"
)

// mailbox appends Ada's mail to her test mailbox over IMAP (dated as
// sent) and connects the mailbox to her Hearth account.
func mailbox(ada *Client, addr string, docs []*corpus.Doc) error {
	c, err := imapclient.DialInsecure(addr, nil)
	if err != nil {
		return fmt.Errorf("mailbox: %w", err)
	}
	defer c.Close()
	if err := c.Login(AdaMail, "pass").Wait(); err != nil {
		return fmt.Errorf("mailbox: %w", err)
	}
	for _, d := range docs {
		if d.Kind != "mail" {
			continue
		}
		raw := d.Bytes()
		cmd := c.Append("INBOX", int64(len(raw)), &imap.AppendOptions{Time: d.Date})
		if _, err := cmd.Write(raw); err != nil {
			return err
		}
		if err := cmd.Close(); err != nil {
			return err
		}
		if _, err := cmd.Wait(); err != nil {
			return fmt.Errorf("mailbox: append %s: %w", d.ID, err)
		}
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	p, _ := strconv.Atoi(port)
	return ada.JSON("POST", "/api/v1/mail/accounts/imap", map[string]any{"password": "pass", "imap": map[string]any{
		"host": host, "port": p, "security": "none", "username": AdaMail, "smtpHost": host, "smtpPort": p, "smtpSecurity": "none",
		"name": "Ada Marsh", "email": AdaMail}}, nil)
}

// pim imports Ada's events and contacts into her own calendar and
// address book, and adds her tasks to her first task list.
func pim(ada *Client, docs []*corpus.Doc) error {
	var cols struct {
		Collections []struct {
			ID   int64  `json:"id"`
			Kind string `json:"kind"`
		} `json:"collections"`
	}
	first := func(kind string) (int64, error) {
		if err := ada.JSON("GET", "/api/v1/pim/collections?kind="+kind, nil, &cols); err != nil {
			return 0, err
		}
		if len(cols.Collections) == 0 {
			return 0, fmt.Errorf("pim: Ada has no %s", kind)
		}
		return cols.Collections[0].ID, nil
	}
	cal, err := first("calendar")
	if err != nil {
		return err
	}
	if _, err := ada.Do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/import", cal), "text/calendar", bytes.NewReader(corpus.Calendar(docs))); err != nil {
		return err
	}
	book, err := first("addressbook")
	if err != nil {
		return err
	}
	if _, err := ada.Do("POST", fmt.Sprintf("/api/v1/contacts/import?book=%d", book), "text/vcard", bytes.NewReader(corpus.AddressBook(docs))); err != nil {
		return err
	}
	var lists struct {
		Lists []struct {
			ID int64 `json:"id"`
		} `json:"lists"`
	}
	if err := ada.JSON("GET", "/api/v1/tasks/lists", nil, &lists); err != nil {
		return err
	}
	if len(lists.Lists) == 0 {
		return fmt.Errorf("pim: Ada has no task list")
	}
	for _, d := range docs {
		if d.Kind != "task" || d.Owner != corpus.Ada {
			continue
		}
		title, desc, due := d.Title, d.Fields["description"], d.Fields["due"]
		if err := ada.JSON("POST", "/api/v1/tasks", map[string]any{"list": lists.Lists[0].ID,
			"task": map[string]any{"summary": title, "description": desc, "due": due}}, nil); err != nil {
			return err
		}
	}
	return nil
}

// sitesOf makes the three sites: the intranet (Ada's), the clinic's
// staff site (Ben's, Ada may read it) and the board's (Ben's; Ada has no
// access). Each gets its published pages, and the first two an
// equipment register.
func sitesOf(ada, ben *Client, byOwner map[string][]*corpus.Doc) error {
	for _, s := range []struct {
		slug        string
		owner       *Client
		adaReads    bool
		hasRegister bool
	}{{corpus.SiteIntranet, ada, true, true}, {corpus.SiteClinic, ben, true, true}, {corpus.SiteBoard, ben, false, false}} {
		var site struct {
			ID int64 `json:"id"`
		}
		if err := s.owner.JSON("POST", "/api/v1/spaces", map[string]any{"title": corpus.SiteTitles[s.slug], "template": "blank"}, &site); err != nil {
			return err
		}
		base := fmt.Sprintf("/api/v1/spaces/%d", site.ID)
		if s.owner == ben && s.adaReads {
			if err := ben.JSON("PUT", base+"/permissions", map[string]any{"object": map[string]any{"kind": "space", "id": site.ID},
				"grants": []map[string]any{{"kind": "user", "id": ben.ID, "level": "full"}, {"kind": "user", "id": ada.ID, "level": "read"}}}, nil); err != nil {
				return err
			}
		}
		docs := byOwner["site:"+s.slug]
		for _, d := range docs {
			if d.Kind != "page" {
				continue
			}
			var page struct {
				ID int64 `json:"id"`
			}
			var text []string
			for _, bl := range d.Blocks {
				text = append(text, bl.Text)
			}
			if err := s.owner.JSON("POST", base+"/pages", map[string]any{"kind": "page", "title": d.Title,
				"content": map[string]any{"blocks": []map[string]any{{"id": "t1", "kind": "text", "span": 3, "text": strings.Join(text, "\n\n")}}}}, &page); err != nil {
				return err
			}
			if err := s.owner.JSON("POST", fmt.Sprintf("%s/pages/%d/publish", base, page.ID), map[string]any{"comment": ""}, nil); err != nil {
				return err
			}
		}
		if !s.hasRegister {
			continue
		}
		var list struct {
			ID int64 `json:"id"`
		}
		if err := s.owner.JSON("POST", base+"/lists", map[string]any{"title": "Equipment register", "template": "custom"}, &list); err != nil {
			return err
		}
		var col struct {
			Key string `json:"key"`
		}
		if err := s.owner.JSON("POST", base+"/columns", map[string]any{"listId": list.ID, "title": "Details", "kind": "note", "settings": map[string]any{}}, &col); err != nil {
			return err
		}
		if col.Key == "" {
			return fmt.Errorf("sites: the new column has no key")
		}
		for _, d := range docs {
			if d.Kind != "item" {
				continue
			}
			if err := s.owner.JSON("POST", fmt.Sprintf("%s/lists/%d/items", base, list.ID), map[string]any{"data": map[string]any{"title": d.Title, col.Key: d.Fields["details"]}}, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

package mailapp

import (
	"context"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jmap"
)

// Sent messages that went to Trash with a conversation (hearth mail
// sent-in-trash).
//
// Until 25 December 2026 the Mail screen's Delete, Archive, Junk and Move
// changed every message of a conversation, whichever folders they were in
// (store.ts, moveThreads): each was added to the folder chosen, and taken
// out of the folder on screen only. So a conversation deleted from the
// Inbox put the person's own replies in Trash while they stayed in Sent,
// and a mail server that empties Trash and Junk after some days removes
// such a message whole, from Sent too.
//
// What tells the fault apart:
//
//   - In Trash (or Junk) and in Sent at once: the fault. Deleting from
//     Sent itself takes a message out of Sent, and so does every mail
//     program that moves it. These are what --restore puts right.
//   - In Trash (or Junk) and in some other folder: the same fault the other
//     way round (a conversation deleted from Sent or from another folder
//     took what was in the Inbox along), and the person's own drafts.
//   - In Trash only: deleted from Sent on purpose, by another mail program,
//     or as a whole conversation from a search. Nothing left in the mailbox
//     says which, so these are counted and never moved.
//
// An IMAP mailbox has one copy of a message per folder, so the fault put a
// second copy in Trash and left the one in Sent: these are counted, with
// nothing to restore. Gmail is the exception: a message copied to its Trash
// leaves every other folder, so there the fault looks like a deletion.
//
// Only folders, keywords, the sender, the conversation, the Message-ID and
// the date are asked for: never a subject or a text.

var binProps = []string{"id", "threadId", "mailboxIds", "keywords", "from", "receivedAt", "messageId"}

// BinCount is one kind of message found in Trash or Junk.
type BinCount struct {
	Count int
	// Oldest is when the oldest was sent or arrived; the mail server does
	// not say when a message was put in Trash.
	Oldest time.Time
	// Restored is how many were taken out again.
	Restored int
}

func (b *BinCount) add(e jmap.Email) {
	b.Count++
	if at, err := time.Parse(time.RFC3339, e.ReceivedAt); err == nil && (b.Oldest.IsZero() || at.Before(b.Oldest)) {
		b.Oldest = at
	}
}

// Bin is what one mailbox has in its Trash or its Junk folder.
type Bin struct {
	// Sent are in Sent too: put there with their conversation. In an IMAP
	// mailbox Sent has a copy of its own (SentCopies) and Sent stays zero.
	Sent, SentCopies BinCount
	// Alone are the mailbox's own messages in no other folder; AloneInTalk
	// is how many of them have others of their conversation beside them.
	Alone       BinCount
	AloneInTalk int
	// Others were received, Drafts are unsent; both are in another folder
	// too.
	Others, Drafts BinCount
}

// SentInTrash is one mailbox's report.
type SentInTrash struct {
	Address     string
	Trash, Junk Bin
	// Elsewhere is how many sent messages are in Sent and in a folder other
	// than Trash and Junk (Archive, a folder, the Inbox after a reminder):
	// nothing empties those, so they are only counted.
	Elsewhere int
	// Groups is how many group mailboxes the sign-in reaches; they are not
	// looked into.
	Groups int
	// Err is why the mailbox could not be read; the counts are then not
	// complete.
	Err error
}

// SentInTrashAll reports on every connected mailbox, once each, handing
// each report to report as it is ready. With restore, sent messages that
// are in Trash or Junk as well as in Sent are taken out of Trash and Junk;
// with others too, so are the received messages and drafts that are still
// in a folder of their own. Doing it again changes nothing more.
func (s *Service) SentInTrashAll(ctx context.Context, restore, others bool, report func(SentInTrash)) error {
	rows, err := store.New(s.pool).AllMailAccounts(ctx)
	if err != nil {
		return err
	}
	read := map[string]bool{}
	for _, row := range rows {
		a := fromRow(row)
		// Two people may have connected one mailbox.
		key := strings.ToLower(a.Server + " " + a.Username)
		if read[key] {
			continue
		}
		r := s.sentInTrash(ctx, a, restore, others)
		read[key] = r.Err == nil
		report(r)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

func (s *Service) sentInTrash(ctx context.Context, a MailAccount, restore, others bool) SentInTrash {
	out := SentInTrash{Address: addressOf(a.Username, a.settings)}
	out.Err = func() error {
		r, _, err := s.run(ctx, a,
			jmap.Call("Mailbox/get", map[string]any{"properties": mailboxProps}, "m"),
			jmap.Call("Identity/get", map[string]any{"properties": []string{"email"}}, "i"))
		if err != nil {
			return err
		}
		var boxes struct{ List []jmap.Mailbox }
		var ids struct{ List []jmap.Identity }
		if err := r.Get("m", &boxes); err != nil {
			return err
		}
		if err := r.Get("i", &ids); err != nil {
			return err
		}
		roles := roleIDs(boxes.List)
		own := map[string]bool{strings.ToLower(a.Username): true, strings.ToLower(out.Address): true}
		for _, i := range ids.List {
			own[strings.ToLower(i.Email)] = true
		}
		for _, part := range []struct {
			box string
			bin *Bin
		}{{roles["trash"], &out.Trash}, {roles["junk"], &out.Junk}} {
			if part.box == "" {
				continue
			}
			if err := s.readBin(ctx, a, part.box, roles, own, part.bin, restore, others); err != nil {
				return err
			}
		}
		if a.Kind == KindJMAP && roles["sent"] != "" {
			home := []string{roles["sent"]}
			for _, role := range []string{"trash", "junk"} {
				if roles[role] != "" {
					home = append(home, roles[role])
				}
			}
			found, err := s.idsIn(ctx, a, map[string]any{"operator": "AND", "conditions": []any{
				map[string]any{"inMailbox": roles["sent"]}, map[string]any{"inMailboxOtherThan": home}}})
			if err != nil {
				return err
			}
			out.Elsewhere = len(found)
		}
		return s.checked(ctx, a, func(c jmap.Conn) error {
			sess, err := c.Session(ctx)
			if err == nil {
				out.Groups = max(len(sess.MailAccounts())-1, 0)
			}
			return err
		})
	}()
	return out
}

// readBin counts (and restores) what is in one of the two folders a mail
// server empties by itself.
func (s *Service) readBin(ctx context.Context, a MailAccount, box string, roles map[string]string, own map[string]bool, bin *Bin, restore, others bool) error {
	ids, err := s.idsIn(ctx, a, map[string]any{"inMailbox": box})
	if err != nil {
		return err
	}
	talk := map[string]int{}
	var alone, sent, rest, drafts []jmap.Email
	err = s.eachEmail(ctx, a, ids, binProps, func(e jmap.Email) {
		if !e.MailboxIDs[box] {
			return // taken out since the folder was listed
		}
		talk[e.ThreadID]++
		draft := e.Keywords["$draft"] || (roles["drafts"] != "" && e.MailboxIDs[roles["drafts"]])
		elsewhere := false
		for id, in := range e.MailboxIDs {
			elsewhere = elsewhere || (in && id != roles["trash"] && id != roles["junk"])
		}
		switch {
		case draft && elsewhere:
			drafts = append(drafts, e)
		case draft:
		case roles["sent"] != "" && e.MailboxIDs[roles["sent"]]:
			sent = append(sent, e)
		case elsewhere:
			rest = append(rest, e)
		case len(e.From) > 0 && own[strings.ToLower(e.From[0].Email)]:
			alone = append(alone, e)
		}
	})
	if err != nil {
		return err
	}
	kept := map[string]bool{}
	if a.Kind == KindIMAP && len(alone) > 0 && roles["sent"] != "" {
		ids, err := s.idsIn(ctx, a, map[string]any{"inMailbox": roles["sent"]})
		if err != nil {
			return err
		}
		if err := s.eachEmail(ctx, a, ids, []string{"id", "messageId"}, func(e jmap.Email) {
			for _, id := range e.MessageID {
				kept[id] = true
			}
		}); err != nil {
			return err
		}
	}
	for _, e := range alone {
		if len(e.MessageID) > 0 && kept[e.MessageID[0]] {
			bin.SentCopies.add(e)
			continue
		}
		bin.Alone.add(e)
		if talk[e.ThreadID] > 1 {
			bin.AloneInTalk++
		}
	}
	for _, part := range []struct {
		list  []jmap.Email
		count *BinCount
		put   bool
		stay  string
	}{
		{sent, &bin.Sent, restore, roles["sent"]},
		{rest, &bin.Others, restore && others, ""},
		{drafts, &bin.Drafts, restore && others, ""},
	} {
		for _, e := range part.list {
			part.count.add(e)
		}
		if !part.put {
			continue
		}
		if part.count.Restored, err = s.takeOut(ctx, a, part.list, box, part.stay); err != nil {
			return err
		}
	}
	return nil
}

// takeOut takes messages out of one folder, leaving the others they are
// in, and says how many were. stay is a folder they must end up in. One
// that is in no other folder by now is refused by the mail server, or put
// in stay, never lost.
func (s *Service) takeOut(ctx context.Context, a MailAccount, list []jmap.Email, box, stay string) (int, error) {
	done := 0
	for len(list) > 0 {
		part := list[:min(len(list), 100)]
		list = list[len(part):]
		update := map[string]any{}
		for _, e := range part {
			patch := map[string]any{"mailboxIds/" + box: nil}
			if stay != "" {
				patch["mailboxIds/"+stay] = true
			}
			update[e.ID] = patch
		}
		r, _, err := s.run(ctx, a, jmap.Call("Email/set", map[string]any{"update": update}, "u"))
		if err != nil {
			return done, err
		}
		var set jmap.SetResult
		if err := r.Get("u", &set); err != nil {
			return done, err
		}
		done += len(set.Updated)
	}
	return done, nil
}

// idsIn are the ids of every message a filter finds, asked for in parts.
func (s *Service) idsIn(ctx context.Context, a MailAccount, filter map[string]any) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for {
		r, _, err := s.run(ctx, a, jmap.Call("Email/query", map[string]any{"filter": filter, "position": len(out), "limit": 500,
			"sort": []map[string]any{{"property": "receivedAt", "isAscending": false}}}, "q"))
		if err != nil {
			return nil, err
		}
		var q struct {
			IDs []string `json:"ids"`
		}
		if err := r.Get("q", &q); err != nil {
			return nil, err
		}
		had := len(out)
		for _, id := range q.IDs {
			// Mail arriving meanwhile shifts the places: one may come twice.
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
		if len(out) == had {
			return out, nil
		}
	}
}

// eachEmail reads messages by id, some hundred at a time.
func (s *Service) eachEmail(ctx context.Context, a MailAccount, ids, props []string, fn func(jmap.Email)) error {
	for len(ids) > 0 {
		part := ids[:min(len(ids), 250)]
		ids = ids[len(part):]
		r, _, err := s.run(ctx, a, jmap.Call("Email/get", map[string]any{"ids": part, "properties": props}, "g"))
		if err != nil {
			return err
		}
		var got struct{ List []jmap.Email }
		if err := r.Get("g", &got); err != nil {
			return err
		}
		for _, e := range got.List {
			fn(e)
		}
	}
	return nil
}

package mailapp

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"golang.org/x/sync/errgroup"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jmap"
)

// Saving a message's attachments into Files, all at once: "Save all" in
// the reader, and the rules that save a sender's attachments as their
// mail arrives (saverules.go). The bytes go from the mail server into
// Files on the server, as one attachment's "Save to Files" does; the
// message is never changed.

// saveWidth is how many attachments are copied at once: enough to keep
// the mail server and the store busy, few enough that one message with
// many files does not take every connection to the mail server.
const saveWidth = 4

// calendarType is an invitation's calendar part; unnamed, it is the
// invitation card, not a file (the reader leaves it out the same way).
var calendarType = regexp.MustCompile(`(?i)^text/calendar`)

// savable are a message's attachments as the reader lists them: inline
// pictures shown in the text and an invitation's unnamed calendar part
// are not files to save.
func savable(e jmap.Email) []jmap.BodyPart {
	var out []jmap.BodyPart
	for _, p := range e.Attachments {
		if p.BlobID == "" || (p.Disposition == "inline" && p.Cid != "") || (calendarType.MatchString(p.Type) && p.Name == "") {
			continue
		}
		out = append(out, p)
	}
	return out
}

// attachmentsOf reads one message's sender and attachments; shared names
// the group mailbox it is in, "" the person's own (groups.go accountIn).
func (s *Service) attachmentsOf(ctx context.Context, a MailAccount, shared, emailID string) (jmap.Email, error) {
	var got struct{ List []jmap.Email }
	err := s.checked(ctx, a, func(c jmap.Conn) error {
		sess, err := c.Session(ctx)
		if err != nil {
			return err
		}
		acct, err := s.accountIn(sess, shared)
		if err != nil {
			return err
		}
		r, err := jmap.Run(ctx, c, jmap.Using, jmap.Call("Email/get", map[string]any{"accountId": acct, "ids": []string{emailID},
			"properties":     []string{"id", "from", "subject", "attachments"},
			"bodyProperties": []string{"partId", "blobId", "size", "name", "type", "disposition", "cid"}}, "e"))
		if err != nil {
			return err
		}
		return r.Get("e", &got)
	})
	if err != nil {
		return jmap.Email{}, err
	}
	if len(got.List) == 0 {
		return jmap.Email{}, fault.NotFound
	}
	return got.List[0], nil
}

// SaveAll copies every attachment of a message into a folder of Files;
// it returns the files' paths in the message's order. shared is as
// SaveAttachment's.
func (s *Service) SaveAll(ctx context.Context, u User, account int64, shared, emailID, folder string) ([]string, error) {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return nil, err
	}
	if folder == "" {
		folder = "/"
	}
	dir, err := s.files.Stat(ctx, u.files(), folder)
	if err != nil {
		return nil, err
	}
	if !dir.IsDir {
		return nil, fault.New(400, "not_folder", "Choose a folder")
	}
	e, err := s.attachmentsOf(ctx, a, shared, emailID)
	if err != nil {
		return nil, err
	}
	parts := savable(e)
	if len(parts) == 0 {
		return nil, fault.New(400, "no_attachments", "No attachments")
	}
	return s.saveParts(ctx, a, shared, u.files(), dir.Path, parts)
}

// saveParts copies parts into folder. Names are chosen first, one after
// the other (two attachments of one name become "a.pdf" and
// "a (2).pdf"), then the copies run saveWidth at a time.
//
// A file already in the folder with the same name and size is taken as
// this attachment saved before and is not written again: "Save all"
// pressed twice, or a rule's job retried after a failure part-way, does
// not leave copies. Anything else at that name keeps it, and the
// attachment takes the next free name.
func (s *Service) saveParts(ctx context.Context, a MailAccount, shared string, fu files.User, folder string, parts []jmap.BodyPart) ([]string, error) {
	paths := make([]string, len(parts))
	write := make([]bool, len(parts))
	taken := map[string]bool{}
	for i, p := range parts {
		name := cleanName(p.Name)
		ext := path.Ext(name)
		stem := strings.TrimSuffix(name, ext)
		for n := 1; ; n++ {
			if n == 1000 {
				return nil, fault.New(409, "no_free_name", "Too many files with this name")
			}
			candidate := name
			if n > 1 {
				candidate = fmt.Sprintf("%s (%d)%s", stem, n, ext)
			}
			target := path.Join(folder, candidate)
			if taken[target] {
				continue
			}
			have, err := s.files.Stat(ctx, fu, target)
			if errors.Is(err, files.ErrNotFound) {
				paths[i], write[i] = target, true
				break
			}
			if err != nil {
				return nil, err
			}
			if !have.IsDir && have.Size == p.Size {
				paths[i] = target
				break
			}
		}
		taken[paths[i]] = true
	}
	err := s.checked(ctx, a, func(c jmap.Conn) error {
		sess, err := c.Session(ctx)
		if err != nil {
			return err
		}
		acct, err := s.accountIn(sess, shared)
		if err != nil {
			return err
		}
		g, gctx := errgroup.WithContext(ctx)
		g.SetLimit(saveWidth)
		for i, p := range parts {
			if !write[i] {
				continue
			}
			g.Go(func() error {
				rc, _, err := c.Download(gctx, acct, p.BlobID)
				if err != nil {
					return err
				}
				defer rc.Close()
				_, _, err = s.files.Write(gctx, fu, paths[i], rc, -1, files.WriteOptions{IfNoneMatch: "*"})
				return err
			})
		}
		return g.Wait()
	})
	if err != nil {
		return nil, err
	}
	return paths, nil
}

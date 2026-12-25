package mailapp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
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

// cidRef finds the pictures a message's HTML shows (cid:<Content-ID>).
var cidRef = regexp.MustCompile(`(?i)cid:([^\s"'<>)]+)`)

// savable are a message's attachments as the reader lists them (web
// core/html.ts attachedFiles): pictures shown in the text and an
// invitation's unnamed calendar part are not files to save. An inline
// picture no text shows is one, and so is a PDF sent inline (Apple Mail
// sends both).
func savable(e jmap.Email) []jmap.BodyPart {
	shown := map[string]bool{}
	for _, p := range e.HTMLBody {
		for _, m := range cidRef.FindAllStringSubmatch(e.BodyValues[p.PartID].Value, -1) {
			shown[cidName(strings.ReplaceAll(m[1], "&amp;", "&"))] = true
		}
	}
	var out []jmap.BodyPart
	for _, p := range e.Attachments {
		picture := p.Disposition == "inline" && strings.HasPrefix(strings.ToLower(p.Type), "image/") && shown[cidName(p.Cid)]
		if p.BlobID == "" || picture || (calendarType.MatchString(p.Type) && p.Name == "") {
			continue
		}
		out = append(out, p)
	}
	return out
}

// cidName is a Content-ID, or a cid: address, as the two are compared:
// without its brackets, percent-encoding undone (RFC 2392).
func cidName(s string) string {
	s = strings.TrimSuffix(strings.TrimPrefix(s, "<"), ">")
	if d, err := url.PathUnescape(s); err == nil {
		return d
	}
	return s
}

// attachmentsOf reads one message's sender and attachments; shared names
// the group mailbox it is in, "" the person's own (groups.go accountIn).
// Its HTML comes too, to tell the pictures it shows from files (savable).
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
			"properties": []string{"id", "from", "subject", "attachments", "htmlBody", "bodyValues"}, "fetchHTMLBodyValues": true,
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
func (s *Service) saveParts(ctx context.Context, a MailAccount, shared string, fu files.User, folder string, parts []jmap.BodyPart) ([]string, error) {
	var paths []string
	err := s.checked(ctx, a, func(c jmap.Conn) error {
		sess, err := c.Session(ctx)
		if err != nil {
			return err
		}
		acct, err := s.accountIn(sess, shared)
		if err != nil {
			return err
		}
		var write []bool
		if paths, write, err = s.saveNames(ctx, c, acct, fu, folder, parts); err != nil {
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

// saveNames chooses each part's place in folder, and says which are still
// to be written.
//
// A file already there with the same name and the same bytes is this
// attachment saved before and is not written again: "Save all" pressed
// twice, or a rule's job retried after a failure part-way, does not leave
// copies. Anything else at that name keeps it, also a file of the same
// size (last month's form with one digit changed), and the attachment
// takes the next free name.
func (s *Service) saveNames(ctx context.Context, c jmap.Conn, acct string, fu files.User, folder string, parts []jmap.BodyPart) (paths []string, write []bool, err error) {
	paths = make([]string, len(parts))
	write = make([]bool, len(parts))
	taken := map[string]bool{}
	for i, p := range parts {
		name := cleanName(p.Name)
		ext := path.Ext(name)
		stem := strings.TrimSuffix(name, ext)
		for n := 1; ; n++ {
			if n == 1000 {
				return nil, nil, fault.New(409, "no_free_name", "Too many files with this name")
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
				return nil, nil, err
			}
			if have.IsDir || have.Size != p.Size {
				continue
			}
			same, err := s.savedBefore(ctx, c, acct, fu, target, p.BlobID)
			if err != nil {
				return nil, nil, err
			}
			if same {
				paths[i] = target
				break
			}
		}
		taken[paths[i]] = true
	}
	return paths, write, nil
}

// savedBefore says whether the file at target holds exactly the
// attachment's bytes.
func (s *Service) savedBefore(ctx context.Context, c jmap.Conn, acct string, fu files.User, target, blobID string) (bool, error) {
	blob, _, err := c.Download(ctx, acct, blobID)
	if err != nil {
		return false, err
	}
	defer blob.Close()
	file, _, err := s.files.Read(ctx, fu, target, 0, -1)
	if err != nil {
		return false, err
	}
	defer file.Close()
	return sameBytes(blob, file)
}

// sameBytes compares two streams, stopping at the first difference.
func sameBytes(a, b io.Reader) (bool, error) {
	x, y := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		n, errA := io.ReadFull(a, x)
		m, errB := io.ReadFull(b, y)
		for _, err := range []error{errA, errB} {
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				return false, err
			}
		}
		if !bytes.Equal(x[:n], y[:m]) {
			return false, nil
		}
		if errA != nil || errB != nil {
			return true, nil // both ended: the last pieces were equal
		}
	}
}

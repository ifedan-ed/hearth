package mailapp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jmap"
	"hearth/internal/shares"
)

// Mail and Files without a download and upload in between: a file from
// Files becomes an attachment on the server, a large one goes out as a
// read-only share link, and an attachment is saved into Files from the
// mail server directly.

// attachFolder is where large local files sent as links are put.
const attachFolder = "/Mail attachments"

// Attached is a file that became a blob of the sending account.
type Attached struct {
	jmap.Blob
	Name string `json:"name"`
}

// AttachFile copies a Hearth file into a blob of one of the person's
// accounts, read from Files as the person (the account is checked by
// AttachRead, once); with shared, a blob of that group mailbox of the
// account's sign-in (groups.go), which the message is then sent from.
func (s *Service) AttachFile(ctx context.Context, u User, account int64, shared, p string) (Attached, error) {
	rc, node, err := s.files.Read(ctx, u.files(), p, 0, -1)
	if err != nil {
		return Attached{}, err
	}
	defer rc.Close()
	return s.AttachRead(ctx, u, account, shared, node, rc)
}

// AttachRead makes a file already opened by the caller (node, its bytes
// in r) a blob of one of the person's accounts. For a caller that reads
// Files as someone narrower than the person mail knows (the Copilot,
// whose reads keep out what the person switched off: User carries no
// such rule), so the file is read by the caller's own rule and only the
// bytes come here. shared is as AttachFile's ("": the person's own).
func (s *Service) AttachRead(ctx context.Context, u User, account int64, shared string, node files.Node, r io.Reader) (Attached, error) {
	if node.IsDir {
		return Attached{}, fault.New(400, "is_folder", "A folder cannot be attached; send it as a link")
	}
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return Attached{}, err
	}
	mime := node.Mime
	if mime == "" {
		mime = "application/octet-stream"
	}
	var out Attached
	err = s.checked(ctx, a, func(c jmap.Conn) error {
		sess, err := c.Session(ctx)
		if err != nil {
			return err
		}
		acct, err := s.accountIn(sess, shared)
		if err != nil {
			return err
		}
		b, err := c.Upload(ctx, acct, mime, r)
		out = Attached{Blob: b, Name: node.Name}
		return err
	})
	return out, err
}

// FileLink is a file shared for a message.
type FileLink struct {
	URL  string `json:"url"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// ShareLink makes a read-only public link to a file or folder, for a
// message too big to carry it.
func (s *Service) ShareLink(ctx context.Context, u User, p string) (FileLink, error) {
	node, err := s.files.Stat(ctx, u.files(), p)
	if err != nil {
		return FileLink{}, err
	}
	read := files.PermRead
	sh, err := s.shares.Create(ctx, u.files(), shares.Request{Path: node.Path, Type: shares.TypeLink, Permissions: &read})
	if err != nil {
		return FileLink{}, err
	}
	return FileLink{URL: sh.URL, Name: node.Name, Size: node.Size}, nil
}

// UploadTarget is where a local file sent as a link goes: a free name in
// the person's "Mail attachments" folder, made if missing. The browser
// uploads it there with the ordinary (chunked) upload, then asks for the
// link.
func (s *Service) UploadTarget(ctx context.Context, u User, name string) (string, error) {
	name = cleanName(name)
	if _, err := s.files.Stat(ctx, u.files(), attachFolder); errors.Is(err, files.ErrNotFound) {
		if _, err := s.files.Mkdir(ctx, u.files(), attachFolder); err != nil && !errors.Is(err, files.ErrExists) {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	return s.freeName(ctx, u, attachFolder, name)
}

// SaveAttachment writes a blob of a message into a folder of Files,
// under a free name; it returns the file's path. shared names the group
// mailbox the message is in, when it is not the person's own.
func (s *Service) SaveAttachment(ctx context.Context, u User, account int64, shared, blobID, name, folder string) (string, error) {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return "", err
	}
	if folder == "" {
		folder = "/"
	}
	dir, err := s.files.Stat(ctx, u.files(), folder)
	if err != nil {
		return "", err
	}
	if !dir.IsDir {
		return "", fault.New(400, "not_folder", "Choose a folder")
	}
	target, err := s.freeName(ctx, u, dir.Path, cleanName(name))
	if err != nil {
		return "", err
	}
	err = s.checked(ctx, a, func(c jmap.Conn) error {
		sess, err := c.Session(ctx)
		if err != nil {
			return err
		}
		acct, err := s.accountIn(sess, shared)
		if err != nil {
			return err
		}
		rc, _, err := c.Download(ctx, acct, blobID)
		if err != nil {
			return err
		}
		defer rc.Close()
		_, _, err = s.files.Write(ctx, u.files(), target, rc, -1, files.WriteOptions{IfNoneMatch: "*"})
		return err
	})
	return target, err
}

// freeName is folder/name, or "name (2).ext" and so on when taken.
func (s *Service) freeName(ctx context.Context, u User, folder, name string) (string, error) {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i < 1000; i++ {
		candidate := name
		if i > 1 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		p := path.Join(folder, candidate)
		_, err := s.files.Stat(ctx, u.files(), p)
		if errors.Is(err, files.ErrNotFound) {
			return p, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", fault.New(409, "no_free_name", "Too many files with this name")
}

// cleanName keeps a file name a name: no folders, no control characters.
func cleanName(name string) string {
	name = strings.ToValidUTF8(name, "_")
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == '/' || r == '\\' || r == 127 {
			return '_'
		}
		return r
	}, strings.TrimSpace(name))
	if name == "" || name == "." || name == ".." {
		return "attachment"
	}
	if len(name) > 200 {
		ext := path.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		// Cut between letters: half of one is no name Files can store.
		name = strings.ToValidUTF8(name[:200-len(ext)], "") + ext
	}
	return name
}

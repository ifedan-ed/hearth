package mailsrc

// The files a message carries, as documents of their own.
//
// A file is mail like its message: the same kind and scope, so the
// person's areas, their switch for mail search, the Copilot's switch for
// mail and every filter hold for it with nothing added. Its ref is the
// message's with the part after it ("11:M1:2"), its people and date are
// the message's, and its link opens the message, which is also what a
// citation of it names.
//
// What is read:
//   - Documents the index's reader knows (PDF, Office, text), fetched
//     from the mail server by the index's job up to its usual limit.
//   - Pictures and scans, by text recognition, under mail's own switch
//     (index.Settings.OCRMail). Until it is on a picture is not even
//     fetched; its name is found all the same.
//
// Not read: signatures, invitations (the calendar has them) and pictures
// too small to hold words (a sender's logo, a tracking pixel).

import (
	"context"
	"io"
	"mime"
	"path"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/index"
	"hearth/internal/jmap"
)

const (
	// smallPicture: a picture of fewer bytes holds no words worth
	// reading.
	smallPicture = 8 << 10
	// maxFiles bounds the files read of one message.
	maxFiles = 100
)

// messageMime is a message's type in the index, which tells it from its
// files.
const messageMime = "message/rfc822"

// noFile are parts that are no file of the sender's: signatures, keys,
// delivery reports and invitations.
var noFile = map[string]bool{
	"application/pgp-signature": true, "application/pgp-encrypted": true, "application/pgp-keys": true,
	"application/pkcs7-signature": true, "application/x-pkcs7-signature": true,
	"application/pkcs7-mime": true, "application/x-pkcs7-mime": true,
	"application/ms-tnef": true, "application/ics": true, "text/calendar": true,
	"message/delivery-status": true, "message/disposition-notification": true,
}

// pictureTypes are the picture names a sender may have given no type
// ("application/octet-stream").
var pictureTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".tif": "image/tiff", ".tiff": "image/tiff", ".bmp": "image/bmp", ".heic": "image/heic", ".heif": "image/heif"}

// typeOf is a part's media type, from its name when the sender named
// none.
func typeOf(p jmap.BodyPart) string {
	t, _, err := mime.ParseMediaType(p.Type)
	if err != nil {
		t = strings.ToLower(strings.TrimSpace(p.Type))
	}
	if t == "" || t == "application/octet-stream" {
		if pic := pictureTypes[strings.ToLower(path.Ext(p.Name))]; pic != "" {
			return pic
		}
	}
	return t
}

// filesOf are the files of a message that are documents of their own.
func filesOf(e jmap.Email) []jmap.BodyPart {
	var out []jmap.BodyPart
	for _, p := range e.Files() {
		t := typeOf(p)
		if p.PartID == "" || noFile[t] || strings.HasPrefix(t, "image/") && p.Size < smallPicture {
			continue
		}
		if out = append(out, p); len(out) == maxFiles {
			break
		}
	}
	return out
}

// names are the files' names, those that have one.
func names(files []jmap.BodyPart) []string {
	var out []string
	for _, f := range files {
		if n := oneLine(f.Name); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// fileRef is a file's ref in the index.
func fileRef(accountID int64, emailID, part string) string {
	return Ref(accountID, emailID) + ":" + part
}

// loadFile is Load for one file of a message.
func (s *Source) loadFile(id int64, ref, under string, e jmap.Email, files []jmap.BodyPart, part string, at time.Time) (index.Loaded, error) {
	for _, f := range files {
		if f.PartID != part {
			continue
		}
		t, name := typeOf(f), oneLine(f.Name)
		if name == "" {
			name = "attachment"
		}
		picture := strings.HasPrefix(t, "image/")
		return index.Loaded{
			Doc: index.Doc{Kind: Kind, Ref: ref, Scope: Scope(id), Title: name, Path: under + "/" + name, Mime: t,
				People: people(e), Date: at, Size: f.Size, Etag: e.ID},
			Name: name, Picture: picture, Fetch: picture,
			Open: func(ctx context.Context) (io.ReadCloser, error) { return s.open(ctx, id, f.BlobID) },
		}, nil
	}
	return index.Loaded{}, index.ErrGone
}

// open reads a file's bytes from the mail server.
func (s *Source) open(ctx context.Context, account int64, blob string) (io.ReadCloser, error) {
	conn, err := s.accounts.Open(ctx, account)
	if err != nil {
		return nil, err
	}
	sess, err := conn.Session(ctx)
	if err != nil {
		return nil, err
	}
	rc, _, err := conn.Download(ctx, sess.MailAccount(), blob)
	return rc, err
}

// FileText is one file of a message as the index holds it. Text is ""
// with State saying why: "waiting" (a scan or a picture whose words were
// not read), "skipped" or "failed".
type FileText struct {
	Name  string
	State string
	Text  string
}

// FilesText are the files of one of the person's own messages with what
// was read of them, in the index's order. It answers from the index alone,
// each text through the index's check of the person.
func (s *Source) FilesText(ctx context.Context, userID, accountID int64, emailID string) ([]FileText, error) {
	rows, err := s.q.IndexMailAttachments(ctx, store.IndexMailAttachmentsParams{Scope: Scope(accountID), Emails: []string{emailID}})
	if err != nil {
		return nil, err
	}
	out := make([]FileText, 0, len(rows))
	for _, r := range rows {
		f := FileText{Name: r.Title, State: r.State}
		if r.State == index.StateReady {
			_, parts, err := s.x.Read(ctx, index.Viewer{ID: userID}, Kind, r.Ref)
			if err != nil {
				return nil, err
			}
			f.Text = index.Join(parts)
		}
		out = append(out, f)
	}
	return out, nil
}

// Words finds the messages of the named mailboxes that carry a file with
// the query's words in it or in its name, best first, one entry a message:
// what a mail server's own search, which reads messages only, cannot find.
func (s *Source) Words(ctx context.Context, userID int64, text string, accountIDs []int64, limit int) ([]Hit, error) {
	q, err := s.query(ctx, userID, accountIDs, 2*limit)
	if err != nil {
		return nil, err
	}
	q.Text, q.Match, q.NotMimes = text, index.MatchWords, []string{messageMime}
	found, err := s.x.Search(ctx, index.Viewer{ID: userID}, q)
	if err != nil {
		return nil, err
	}
	scored := make([]index.Scored, len(found.Hits))
	for i, h := range found.Hits {
		scored[i] = index.Scored{Kind: h.Kind, Ref: h.Ref}
	}
	return hits(scored, "", limit), nil
}

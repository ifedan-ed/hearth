package imapjmap

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"

	"hearth/internal/jmap"
)

// Uploads wait a day for the message that uses them, as JMAP servers keep
// unused blobs for at least an hour (RFC 8620 6.1).
const uploadTTL = 24 * time.Hour

// Upload keeps bytes in the BlobStore under a new id. The stored value is
// the media type, a newline, then the bytes.
func (c *Conn) Upload(ctx context.Context, accountID, contentType string, r io.Reader) (jmap.Blob, error) {
	if accountID != c.account {
		return jmap.Blob{}, errors.New("imapjmap: unknown account")
	}
	data, err := io.ReadAll(io.LimitReader(r, c.cfg.MaxUpload+1))
	if err != nil {
		return jmap.Blob{}, err
	}
	if int64(len(data)) > c.cfg.MaxUpload {
		return jmap.Blob{}, fmt.Errorf("the file is larger than this account takes (%d MB)", c.cfg.MaxUpload>>20)
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	var b [16]byte
	_, _ = rand.Read(b[:])
	id := "u" + hex.EncodeToString(b[:])
	stored := append([]byte(strings.ReplaceAll(contentType, "\n", "")+"\n"), data...)
	if err := c.blobs.Put(ctx, c.account+"/"+id, stored, uploadTTL); err != nil {
		return jmap.Blob{}, err
	}
	return jmap.Blob{AccountID: c.account, BlobID: id, Type: contentType, Size: int64(len(data))}, nil
}

// Download opens a blob: an upload, a whole message, or one part of one.
func (c *Conn) Download(ctx context.Context, accountID, blobID string) (io.ReadCloser, string, error) {
	if accountID != c.account {
		return nil, "", errors.New("imapjmap: unknown account")
	}
	if err := c.lock(ctx); err != nil {
		return nil, "", err
	}
	data, typ, err := c.blobBytes(ctx, blobID)
	c.unlock()
	if err != nil {
		return nil, "", err
	}
	return io.NopCloser(bytes.NewReader(data)), typ, nil
}

// blobBytes reads a blob's bytes and media type. Callers hold c.mu.
func (c *Conn) blobBytes(ctx context.Context, blobID string) ([]byte, string, error) {
	if strings.HasPrefix(blobID, "u") {
		v, err := c.blobs.Get(ctx, c.account+"/"+blobID)
		if err != nil {
			return nil, "", err
		}
		typ, data, ok := bytes.Cut(v, []byte("\n"))
		if !ok {
			return nil, "", ErrBlobNotFound
		}
		return data, string(typ), nil
	}
	if strings.HasPrefix(blobID, "v") && c.cfg.Sieve.Host != "" {
		b, err := c.sieveText(ctx, blobID)
		return b, "application/sieve", err
	}
	ref, path, ok := parseBlobID(blobID)
	if !ok {
		return nil, "", ErrBlobNotFound
	}
	return c.messageBlob(ctx, ref, path)
}

// messageBlob reads a message, or a part of it, from the server. Callers
// hold c.mu.
func (c *Conn) messageBlob(ctx context.Context, ref emailRef, path string) ([]byte, string, error) {
	if err := c.listFolders(ctx, false); err != nil {
		return nil, "", err
	}
	f := c.acct.folders[ref.folder]
	if f == nil {
		return nil, "", ErrBlobNotFound
	}
	if err := c.ensure(ctx, f); err != nil {
		return nil, "", err
	}
	var raw []byte
	if m := c.lookup(ref.id()); m != nil {
		raws, err := c.fetchRaw(ctx, f, []*message{m})
		if err != nil {
			return nil, "", err
		}
		raw = raws[m.uid]
	} else {
		// Moved or replaced since its id was handed out: a draft saved again
		// is a new message, and its files are named by the old one until the
		// composer has the new names. Read a moment ago, it is still here.
		raw = c.acct.raw.get(ref.id())
	}
	if raw == nil {
		return nil, "", ErrBlobNotFound
	}
	if path == "" {
		return raw, "message/rfc822", nil
	}
	pt := parseMessage(raw).root.find(path)
	if pt == nil {
		return nil, "", ErrBlobNotFound
	}
	if pt.typ == "text/calendar" {
		// An invitation is read by Hearth, which takes UTF-8.
		s, _ := pt.text()
		return []byte(s), pt.typ, nil
	}
	return pt.data, withCharset(pt.typ, pt.charset), nil
}

// withCharset is a media type with the charset a text is in, when it is
// known: the bytes are given as they are.
func withCharset(typ, charset string) string {
	if charset != "" && strings.HasPrefix(typ, "text/") {
		if t := mime.FormatMediaType(typ, map[string]string{"charset": charset}); t != "" {
			return t
		}
	}
	return typ
}

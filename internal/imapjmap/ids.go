package imapjmap

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// Names for JMAP objects. JMAP ids must be stable and opaque; IMAP names a
// message by folder, UIDVALIDITY and UID, so an email id carries all
// three. Moving a message gives it a new id, which JMAP allows (the web
// app re-reads the list after a move), and a changed UIDVALIDITY makes
// every old id of that folder unknown, as it should.
//
//	folder  f<10 hex of sha256(folder name)>
//	email   <folder>.<uidvalidity base36>.<uid base36>
//	blob    <email>~<part path>   (part path "" is the whole message)
//	upload  u<random hex>
//	thread  t<12 hex of sha256(root Message-ID)>, or t.<email id> alone

// folderID names a folder by its IMAP name.
func folderID(name string) string {
	h := sha256.Sum256([]byte(name))
	return "f" + hex.EncodeToString(h[:5])
}

// emailRef is a message's place on the server.
type emailRef struct {
	folder      string // folder id
	uidValidity uint32
	uid         uint32
}

func (r emailRef) id() string {
	return r.folder + "." + strconv.FormatUint(uint64(r.uidValidity), 36) + "." + strconv.FormatUint(uint64(r.uid), 36)
}

// parseEmailID reads an email id back; ok is false for anything else.
func parseEmailID(id string) (emailRef, bool) {
	parts := strings.Split(id, ".")
	if len(parts) != 3 || !strings.HasPrefix(parts[0], "f") {
		return emailRef{}, false
	}
	v, err1 := strconv.ParseUint(parts[1], 36, 32)
	u, err2 := strconv.ParseUint(parts[2], 36, 32)
	if err1 != nil || err2 != nil || u == 0 {
		return emailRef{}, false
	}
	return emailRef{folder: parts[0], uidValidity: uint32(v), uid: uint32(u)}, true
}

// blobOf names a part of a message ("" for the whole of it).
func blobOf(email, part string) string { return email + "~" + part }

// parseBlobID splits a message blob id; ok is false for uploads and
// anything unknown.
func parseBlobID(id string) (emailRef, string, bool) {
	email, part, found := strings.Cut(id, "~")
	if !found {
		return emailRef{}, "", false
	}
	r, ok := parseEmailID(email)
	if !ok {
		return emailRef{}, "", false
	}
	for _, n := range strings.Split(part, ".") {
		if part != "" {
			if _, err := strconv.Atoi(n); err != nil {
				return emailRef{}, "", false
			}
		}
	}
	return r, part, true
}

// threadFor names a conversation by its root Message-ID; a message
// without one is a conversation of its own.
func threadFor(root, emailID string) string {
	if root == "" {
		return "t." + emailID
	}
	h := sha256.Sum256([]byte(strings.ToLower(root)))
	return "t" + hex.EncodeToString(h[:6])
}

// partPath writes an IMAP part path ([1 2] -> "1.2").
func partPath(p []int) string {
	s := make([]string, len(p))
	for i, n := range p {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ".")
}

// stateString is a state the connector hands out: its instance tag and a
// change counter. A state from another instance (or before a restart)
// cannot be compared and is answered with cannotCalculateChanges.
func stateString(tag string, n uint64) string { return fmt.Sprintf("%s-%d", tag, n) }

func parseState(tag, s string) (uint64, bool) {
	t, n, ok := strings.Cut(s, "-")
	if !ok || t != tag {
		return 0, false
	}
	v, err := strconv.ParseUint(n, 10, 64)
	return v, err == nil
}

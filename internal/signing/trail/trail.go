// Package trail is the rule that makes a signing request's audit trail
// tamper-evident: every event carries the SHA-256 of itself and of the
// event before it, so changing, removing, inserting or reordering any
// event breaks every hash after it. The last hash (the head) is sealed
// into the signing record (internal/signing), so a trail can be checked
// against it long after.
//
// The rule is deliberately simple enough to re-implement anywhere: the
// hash covers a fixed list of fields, each written as its length in bytes,
// a colon, the field and a newline (a netstring-like encoding, so no field
// can run into the next and no JSON or escaping rules are involved). The
// same rule exists in SQL (sign_event_hash, migration 35) and in the
// outside checker scripts/signing-legal/verify_trail.py; tests hold all
// three to the same answers.
package trail

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Format names the hash rule and the exported trail's layout.
const Format = "hearth-signing-trail/1"

// domain starts every hash input, so a trail hash can never be mistaken
// for a hash of anything else.
const domain = "hearth-signing-trail-v1\n"

// TimeLayout is how an event's time enters the hash: UTC with
// microseconds, the precision Postgres keeps.
const TimeLayout = "2006-01-02T15:04:05.000000Z"

// Event is one audit entry as it is hashed and exported.
type Event struct {
	Seq    int       `json:"seq"`
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Actor  string    `json:"actor"`
	Signer int64     `json:"signer,omitempty"`
	IP     string    `json:"ip"`
	// UserAgent is the browser's own description of itself.
	UserAgent    string `json:"userAgent"`
	SHA256Before string `json:"sha256Before"`
	SHA256After  string `json:"sha256After"`
	Detail       string `json:"detail"`
	Prev         string `json:"prev"`
	Hash         string `json:"hash"`
}

// Stamp is t as the hash takes it.
func Stamp(t time.Time) string { return t.UTC().Format(TimeLayout) }

// Hash is the hash of e in request's trail, given the previous event's
// hash (e.Prev, "" for the first). e.Hash is not read.
func Hash(request int64, e Event) string {
	signer := ""
	if e.Signer != 0 {
		signer = strconv.FormatInt(e.Signer, 10)
	}
	var b strings.Builder
	b.WriteString(domain)
	for _, f := range []string{e.Prev, strconv.FormatInt(request, 10), strconv.Itoa(e.Seq), Stamp(e.At), e.Kind, e.Actor,
		signer, e.IP, e.UserAgent, e.SHA256Before, e.SHA256After, e.Detail} {
		b.WriteString(strconv.Itoa(len(f)))
		b.WriteByte(':')
		b.WriteString(f)
		b.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// Next fills in e's sequence number, previous hash and hash as the event
// after last (nil: the first event).
func Next(request int64, last *Event, e Event) Event {
	e.Seq, e.Prev = 1, ""
	if last != nil {
		e.Seq, e.Prev = last.Seq+1, last.Hash
	}
	e.Hash = Hash(request, e)
	return e
}

// Broken says where a trail stops being what was recorded.
type Broken struct {
	Seq    int
	Reason string
}

func (b *Broken) Error() string {
	return fmt.Sprintf("audit trail broken at event %d: %s", b.Seq, b.Reason)
}

// Verify checks a whole trail, in order: numbered from 1 without gaps,
// each linked to the one before, each hash right. It returns the head
// (the last hash; "" for no events) or a *Broken.
func Verify(request int64, events []Event) (string, error) {
	prev := ""
	for i, e := range events {
		if err := Follows(request, i+1, prev, e); err != nil {
			return "", err
		}
		prev = e.Hash
	}
	return prev, nil
}

// Follows checks one event of a trail: that it is the n-th (from 1), linked
// to the one whose hash is prev, its own hash right. It returns nil or a
// *Broken.
func Follows(request int64, n int, prev string, e Event) error {
	switch {
	case e.Seq != n:
		return &Broken{Seq: n, Reason: fmt.Sprintf("numbered %d", e.Seq)}
	case e.Prev != prev:
		return &Broken{Seq: e.Seq, Reason: "does not follow the event before it"}
	case Hash(request, e) != e.Hash:
		return &Broken{Seq: e.Seq, Reason: "changed after it was recorded"}
	}
	return nil
}

// Export is a trail as it travels inside a signing record (an attachment
// of the completion certificate) and can be checked by anyone with the
// rule above.
type Export struct {
	Format  string `json:"format"`
	Request int64  `json:"request"`
	// Origin is the Hearth that kept the trail.
	Origin   string            `json:"origin"`
	Document ExportDocument    `json:"document"`
	Signers  []ExportSigner    `json:"signers"`
	Events   []Event           `json:"events"`
	Head     string            `json:"head"`
	Texts    map[string]string `json:"disclosures,omitempty"`
}

// ExportDocument names the document by its fingerprints.
type ExportDocument struct {
	Name           string `json:"name"`
	OriginalSHA256 string `json:"originalSha256"`
	// SignedSHA256 and SignedBytes: the completed document. A later archive
	// timestamp appends to the file, so its first SignedBytes bytes keep
	// this hash.
	SignedSHA256 string `json:"signedSha256,omitempty"`
	SignedBytes  int    `json:"signedBytes,omitempty"`
	Status       string `json:"status"`
}

// ExportSigner is one signer and how they were identified.
type ExportSigner struct {
	ID       int64  `json:"id"`
	Position int    `json:"position"`
	Name     string `json:"name"`
	Email    string `json:"email,omitempty"`
	Account  string `json:"account,omitempty"`
	Status   string `json:"status"`
	// Method is the identity check the sender chose (link, email_code,
	// account); Verified its result.
	Method      string     `json:"method"`
	Verified    string     `json:"verified,omitempty"`
	VerifiedAt  *time.Time `json:"verifiedAt,omitempty"`
	ConsentedAt *time.Time `json:"consentedAt,omitempty"`
	// Disclosure is the SHA-256 of the text agreed to (Texts holds it).
	Disclosure string     `json:"disclosure,omitempty"`
	SignedAt   *time.Time `json:"signedAt,omitempty"`
}

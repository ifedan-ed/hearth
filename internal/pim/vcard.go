package pim

// Reading vCards (RFC 6350, and 3.0 as RFC 2426 and most phones still
// write it): checking what a client stores and what search reads.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/emersion/go-vcard"
)

// ParseVCards reads every card in a text (an import may hold many).
func ParseVCards(data []byte) ([]vcard.Card, error) {
	dec := vcard.NewDecoder(bytes.NewReader(data))
	var out []vcard.Card
	for {
		c, err := dec.Decode()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("not a valid vCard: %w", err)
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, errors.New("no contact in this file")
	}
	return out, nil
}

// EncodeVCard writes one card.
func EncodeVCard(c vcard.Card) ([]byte, error) {
	var b bytes.Buffer
	if err := vcard.NewEncoder(&b).Encode(c); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// readCard checks a stored card: one card, a version, a UID, and a name.
// RFC 6352 5.1 requires the UID; FN is required by both versions.
func readCard(data []byte) (vcard.Card, error) {
	cards, err := ParseVCards(data)
	if err != nil {
		return nil, invalid("%s", err.Error())
	}
	if len(cards) != 1 {
		return nil, invalid("one resource holds one contact (%d here)", len(cards))
	}
	c := cards[0]
	switch c.Value(vcard.FieldVersion) {
	case "3.0", "4.0":
	default:
		return nil, invalid("vCard version 3.0 or 4.0 is needed")
	}
	if strings.TrimSpace(c.Value(vcard.FieldUID)) == "" {
		return nil, invalid("the contact has no UID")
	}
	if strings.TrimSpace(c.Value(vcard.FieldFormattedName)) == "" && c.Name() == nil {
		return nil, invalid("the contact has no name (FN)")
	}
	return c, nil
}

// cardUID is the card's UID with the "urn:uuid:" form vCard 4 uses
// accepted as is (it is the UID).
func cardUID(c vcard.Card) string { return strings.TrimSpace(c.Value(vcard.FieldUID)) }

// cardTexts are what search reads for a contact.
func cardTexts(c vcard.Card) (title, search string) {
	title = strings.TrimSpace(c.Value(vcard.FieldFormattedName))
	if title == "" {
		if n := c.Name(); n != nil {
			title = strings.TrimSpace(strings.Join(nonEmpty([]string{n.HonorificPrefix, n.GivenName, n.AdditionalName, n.FamilyName, n.HonorificSuffix}), " "))
		}
	}
	parts := []string{title, c.Value(vcard.FieldNickname), c.Value(vcard.FieldOrganization), c.Value(vcard.FieldTitle), c.Value(vcard.FieldNote)}
	parts = append(parts, c.Values(vcard.FieldEmail)...)
	for _, t := range c.Values(vcard.FieldTelephone) {
		parts = append(parts, t, digits(t))
	}
	for _, a := range c.Addresses() {
		parts = append(parts, a.Locality, a.Region, a.Country, a.StreetAddress)
	}
	parts = append(parts, c.Categories()...)
	return title, strings.ToLower(strings.Join(nonEmpty(parts), " "))
}

// digits keeps a phone number's digits, so "0151 234" finds "+49151234".
func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

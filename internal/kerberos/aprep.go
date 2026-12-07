package kerberos

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"

	"github.com/jcmturner/gofork/encoding/asn1"
	"github.com/jcmturner/gokrb5/v8/asn1tools"
	"github.com/jcmturner/gokrb5/v8/crypto"
	"github.com/jcmturner/gokrb5/v8/iana"
	"github.com/jcmturner/gokrb5/v8/iana/asnAppTag"
	"github.com/jcmturner/gokrb5/v8/iana/keyusage"
	"github.com/jcmturner/gokrb5/v8/iana/msgtype"
	"github.com/jcmturner/gokrb5/v8/messages"
)

// The mutual-authentication answer (RFC 4120, 5.5.2; RFC 4121, 4.1): a
// KRB_AP_REP whose encrypted part repeats the client's authenticator time,
// sealed with the session key only the real service could have read from
// the ticket. The client checks the time and so knows it spoke to the
// service. gokrb5 reads AP-REPs but cannot write one; this writes it from
// the library's own message types, so the encoding is the library's.

// tokAPRep is the GSS token id of an AP-REP (RFC 4121, 4.1).
var tokAPRep = []byte{0x02, 0x00}

// apRep is the GSS-framed AP-REP answering a verified request: the
// generic token header with the Kerberos OID (RFC 2743, 3.1), the token
// id, then the message.
func apRep(req messages.APReq) ([]byte, error) {
	seq := make([]byte, 4)
	if _, err := rand.Read(seq); err != nil {
		return nil, err
	}
	part := messages.EncAPRepPart{
		CTime: req.Authenticator.CTime,
		Cusec: req.Authenticator.Cusec,
		// The service's first sequence number. The client takes it for
		// later per-message tokens, which HTTP never sends; it is set
		// because some clients expect one in every AP-REP. Kept below 2^31
		// so no client reads it as negative.
		SequenceNumber: int64(binary.BigEndian.Uint32(seq) & 0x3fffffff),
	}
	b, err := asn1.Marshal(part)
	if err != nil {
		return nil, fmt.Errorf("kerberos: AP-REP part: %w", err)
	}
	b = asn1tools.AddASNAppTag(b, asnAppTag.EncAPRepPart)
	enc, err := crypto.GetEncryptedData(b, req.Ticket.DecryptedEncPart.Key, keyusage.AP_REP_ENCPART, 0)
	if err != nil {
		return nil, fmt.Errorf("kerberos: sealing the AP-REP: %w", err)
	}
	rep, err := asn1.Marshal(messages.APRep{PVNO: iana.PVNO, MsgType: msgtype.KRB_AP_REP, EncPart: enc})
	if err != nil {
		return nil, fmt.Errorf("kerberos: AP-REP: %w", err)
	}
	rep = asn1tools.AddASNAppTag(rep, asnAppTag.APREP)
	oid, err := asn1.Marshal(oidKRB5)
	if err != nil {
		return nil, err
	}
	inner := append(append(oid, tokAPRep...), rep...)
	return asn1tools.AddASNAppTag(inner, 0), nil
}

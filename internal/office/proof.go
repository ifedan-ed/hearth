package office

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"strconv"
	"strings"
	"time"
)

// Proof keys: an engine that signs its WOPI requests (Hearth Office does
// once its keys exist) sends X-WOPI-Proof, the RSA
// PKCS#1 v1.5 SHA-256 signature over the access token, the full request
// address in upper case and X-WOPI-TimeStamp, with X-WOPI-ProofOld made
// with its previous key. Hearth checks them against the keys in the
// engine's discovery, as Microsoft's specification describes:
// the proof with the current key, the old proof with the current key, or
// the proof with the old key (keys are rotated one at a time).

// proofMaxAge is how old a signed request may be (the specification's 20
// minutes).
const proofMaxAge = 20 * time.Minute

// ticksAtUnix is 1970-01-01 in .NET ticks (100 ns since 0001-01-01),
// the unit of X-WOPI-TimeStamp.
const ticksAtUnix = 621355968000000000

// proofData is what is signed: each part as a 4-byte big-endian length
// and its bytes; the time stamp as 8 bytes.
func proofData(token, fullURL string, ticks int64) []byte {
	t, u := []byte(token), []byte(strings.ToUpper(fullURL))
	out := make([]byte, 0, 4+len(t)+4+len(u)+4+8)
	out = binary.BigEndian.AppendUint32(out, uint32(len(t)))
	out = append(out, t...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(u)))
	out = append(out, u...)
	out = binary.BigEndian.AppendUint32(out, 8)
	return binary.BigEndian.AppendUint64(out, uint64(ticks))
}

// ticksOf reads X-WOPI-TimeStamp.
func ticksOf(v string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	return n, err == nil && n > ticksAtUnix
}

// timeOfTicks is the moment a tick count names.
func timeOfTicks(t int64) time.Time {
	return time.Unix(0, (t-ticksAtUnix)*100)
}

// checkProof says whether a request's signature is good under keys.
func checkProof(keys proofKeys, token, fullURL, stamp, proof, proofOld string, now time.Time) bool {
	ticks, ok := ticksOf(stamp)
	if !ok || keys.current == nil {
		return false
	}
	if age := now.Sub(timeOfTicks(ticks)); age > proofMaxAge || age < -proofMaxAge {
		return false
	}
	sum := sha256.Sum256(proofData(token, fullURL, ticks))
	verify := func(k *rsa.PublicKey, sig string) bool {
		if k == nil || sig == "" {
			return false
		}
		b, err := base64.StdEncoding.DecodeString(sig)
		return err == nil && rsa.VerifyPKCS1v15(k, crypto.SHA256, sum[:], b) == nil
	}
	return verify(keys.current, proof) || verify(keys.current, proofOld) || verify(keys.old, proof)
}

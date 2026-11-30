package office

import (
	"errors"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// decodeUTF7 reads a WOPI file-name header (X-WOPI-SuggestedTarget,
// X-WOPI-RelativeTarget, X-WOPI-RequestedName), which the specification
// encodes as UTF-7 (RFC 2152): ASCII as itself, other characters as "+",
// modified base64 of their UTF-16 and an optional "-"; "+-" is "+".
func decodeUTF7(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		if c >= 0x80 {
			// Some clients send the name as plain UTF-8: take it as it is.
			if utf8.ValidString(s) {
				return s, nil
			}
			return "", errors.New("not UTF-7")
		}
		if c != '+' {
			b.WriteByte(c)
			i++
			continue
		}
		j := i + 1
		for j < len(s) && isB64(s[j]) {
			j++
		}
		run := s[i+1 : j]
		if j < len(s) && s[j] == '-' {
			j++
		}
		if run == "" {
			// "+-" is a plus sign; a lone "+" is taken as one too.
			b.WriteByte('+')
			i = j
			continue
		}
		raw := b64Bytes(run)
		units := make([]uint16, len(raw)/2)
		for k := range units {
			units[k] = uint16(raw[2*k])<<8 | uint16(raw[2*k+1])
		}
		b.WriteString(string(utf16.Decode(units)))
		i = j
	}
	return b.String(), nil
}

// b64Bytes decodes UTF-7's base64 runs: no padding, and the bits left
// over after the last whole byte are zero filler.
func b64Bytes(run string) []byte {
	var out []byte
	var acc uint32
	bits := 0
	for i := 0; i < len(run); i++ {
		acc = acc<<6 | uint32(strings.IndexByte(b64Alphabet, run[i]))
		bits += 6
		if bits >= 8 {
			bits -= 8
			out = append(out, byte(acc>>bits))
		}
	}
	return out
}

const b64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

func isB64(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/'
}

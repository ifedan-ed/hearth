// Package qrsvg draws text as a QR code in SVG: one path, crisp at any
// size, a few kilobytes, no image library. Authenticator apps scan it to
// take a TOTP secret (Hearth's own two-factor, and two-step login for
// Bitwarden's apps in Passwords).
package qrsvg

import (
	"fmt"
	"strings"

	"rsc.io/qr"
)

// quiet is the blank margin the QR standard asks around the code, in
// modules.
const quiet = 4

// Draw returns text as an SVG QR code (error correction level M).
func Draw(text string) (string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	n := code.Size + 2*quiet
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, n, n, n, n)
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

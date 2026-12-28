package pictures

import (
	"bytes"
	"context"
	"image"
	_ "image/gif" // the kinds readable knows
	_ "image/jpeg"
	_ "image/png"
	"io"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/imageops"
)

// MaxDocumentBytes is the most one picture put in an Office document may
// weigh: what the Office engine takes (its limits_image_size, 25 MB).
const MaxDocumentBytes = 25 << 20

// svgDocumentWidth is the width an SVG is drawn at for a document: sharp
// across a printed page.
const svgDocumentWidth = 2048

// ErrSealed refuses a picture the server cannot read.
var ErrSealed = fault.Invalid("sealed_picture", "This picture is in an end-to-end encrypted folder, so it cannot be put in a document")

// readable says whether b begins as a JPEG, PNG or GIF does.
func readable(b []byte) bool {
	// Other packages teach image more kinds (WebP).
	_, kind, _ := image.DecodeConfig(bytes.NewReader(b))
	return kind == "jpeg" || kind == "png" || kind == "gif"
}

// ForDocument is a picture's bytes and type as every office program shows
// them: a JPEG, PNG or GIF as it is, anything else (HEIC, WebP, AVIF,
// TIFF, BMP, SVG, or one too large) as a JPEG, or a PNG when it has
// transparency.
func (s *Service) ForDocument(ctx context.Context, u files.User, n files.Node) ([]byte, string, error) {
	if !IsPicture(n) {
		return nil, "", ErrNotPicture
	}
	if s.files.EndToEnd(ctx, u, n.Path) {
		return nil, "", ErrSealed
	}
	mime := strings.ToLower(n.Mime)
	if n.Size <= MaxDocumentBytes && (mime == "image/jpeg" || mime == "image/png" || mime == "image/gif") {
		r, err := s.open(ctx, u, n)
		if err != nil {
			return nil, "", err
		}
		defer r.Close()
		// The file may have been replaced by a larger one since n was read.
		b, err := io.ReadAll(io.LimitReader(r, MaxDocumentBytes+1))
		if err == nil && len(b) > MaxDocumentBytes {
			err = files.ErrPrecondition
		}
		if err != nil || readable(b) {
			return b, mime, err
		}
		// Not what its name says: the picture engine finds out what it is,
		// or refuses it in words, where the editor would warn on its own
		// (a spreadsheet twice).
	}
	if !s.Enabled() {
		return nil, "", imageops.ErrOff
	}
	out := imageops.Output{Format: imageops.JPEG, Quality: 90, Metadata: imageops.KeepNone, SRGB: true, MaxBytes: MaxDocumentBytes}
	width := 0
	if isSVG(n) {
		out.Format, width = imageops.PNG, svgDocumentWidth
	} else {
		info, err := s.Info(ctx, u, n.ID)
		if err != nil {
			return nil, "", err
		}
		if info.Alpha {
			out.Format = imageops.PNG
		}
	}
	res, err := s.render(ctx, u, n, imageops.Recipe{Output: out}, width)
	if err != nil {
		return nil, "", err
	}
	defer res.Close()
	b, err := io.ReadAll(res)
	return b, res.Mime, err
}

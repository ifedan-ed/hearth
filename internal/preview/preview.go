// Package preview makes thumbnails and previews of files: pictures through
// Hearth's picture engine (internal/imageops: decoded, turned upright and
// scaled in a confined process of their own, every kind from JPEG to HEIC
// and SVG, the SVG sanitised first); PDFs are
// rendered by PDFium compiled to WebAssembly and run inside the Go process
// (no cgo, no external program); a video's poster frame comes from an
// ffmpeg binary, the one outside program, because decoding video is not a
// job to rewrite, and it runs only in the jail (video.go, FFmpeg); an
// audio file's thumbnail is its embedded cover.
//
// Text, markdown and code have no thumbnail (ErrUnsupported): the viewer
// shows the text itself.
//
// Every generation is bounded: a pixel cap against decompression bombs, a
// timeout on ffmpeg and PDFium, and a small pool so a burst of requests
// cannot take the server's memory. Callers cache the results (by file id,
// etag and size); this package never stores anything.
package preview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"hearth/internal/imageops"
)

// ErrUnsupported means the type has no preview (or the tool for it is
// switched off); the caller shows an icon instead.
var ErrUnsupported = errors.New("preview: unsupported type")

// ErrTooLarge means the file's picture is bigger than MaxPixels allows.
var ErrTooLarge = errors.New("preview: image too large")

// Source is a file to preview. Open may be called more than once (a
// format sniff, then the real read).
type Source interface {
	Open(ctx context.Context) (io.ReadSeekCloser, error)
	Size() int64
}

// Config sets what the Generator may use.
type Config struct {
	// FFmpeg makes video poster frames, in the jail (NewFFmpeg from
	// FFMPEG_PATH); nil switches video previews off.
	FFmpeg *FFmpeg
	// Images is the picture engine; nil switches picture thumbnails off
	// (pictures are never decoded inside the server).
	Images *imageops.Engine
	// MaxPixels caps the pixels of an image to decode (width x height);
	// default 100 megapixels.
	MaxPixels int
	// Timeout bounds one generation; default 30 s.
	Timeout time.Duration
	// PDFWorkers is how many PDFium instances may render at once (each
	// holds its own WebAssembly memory); default 2. PDFium starts on the
	// first PDF, not at startup.
	PDFWorkers int
	// JPEGQuality for photo thumbnails; default 82.
	JPEGQuality int
}

// Generator makes previews. Safe for concurrent use.
type Generator struct {
	cfg Config

	// pdf draws pages and reads text in the background, and can be stopped;
	// pdfFast reads the text somebody waits for (the Copilot's).
	pdf, pdfFast pdfEngine
	// pdfSlots bounds concurrent renders to the pool's size, so callers
	// queue here (cancellable) rather than inside PDFium.
	pdfSlots chan struct{}
}

// New makes a Generator, filling in defaults for zero values.
func New(cfg Config) *Generator {
	if cfg.MaxPixels <= 0 {
		cfg.MaxPixels = 100_000_000
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.PDFWorkers <= 0 {
		cfg.PDFWorkers = 2
	}
	if cfg.JPEGQuality <= 0 || cfg.JPEGQuality > 100 {
		cfg.JPEGQuality = 82
	}
	return &Generator{cfg: cfg, pdf: pdfEngine{stops: true}, pdfSlots: make(chan struct{}, cfg.PDFWorkers)}
}

// Close releases the PDFium pools that were started.
func (g *Generator) Close() error {
	var errs []error
	for _, e := range []*pdfEngine{&g.pdf, &g.pdfFast} {
		if e.pool != nil {
			errs = append(errs, e.pool.Close())
		}
	}
	return errors.Join(errs...)
}

type kind int

const (
	kindNone kind = iota
	kindImage
	kindVideo
	kindPDF
	kindAudio
	kindEPUB
)

// imageTypes are the picture formats the engine reads.
var imageTypes = map[string]bool{
	"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true,
	"image/bmp": true, "image/x-ms-bmp": true, "image/tiff": true,
	"image/heic": true, "image/heif": true, "image/avif": true, "image/svg+xml": true,
}

var videoTypes = map[string]bool{
	"video/mp4": true, "video/webm": true, "video/quicktime": true, "video/x-matroska": true,
	"video/x-msvideo": true, "video/mpeg": true, "video/ogg": true, "video/3gpp": true,
}

var audioTypes = map[string]bool{
	"audio/mpeg": true, "audio/mp4": true, "audio/x-m4a": true, "audio/flac": true,
	"audio/x-flac": true, "audio/ogg": true,
}

func kindOf(mime string) kind {
	mime = strings.ToLower(strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]))
	switch {
	case imageTypes[mime]:
		return kindImage
	case videoTypes[mime]:
		return kindVideo
	case mime == "application/pdf":
		return kindPDF
	case audioTypes[mime]:
		return kindAudio
	case mime == "application/epub+zip":
		return kindEPUB
	}
	return kindNone
}

// Supported reports whether a file of this type can have a thumbnail with
// this configuration (video needs FFmpeg). Audio is "supported" though
// a file without a cover still answers ErrUnsupported.
func (g *Generator) Supported(mime string) bool {
	switch kindOf(mime) {
	case kindPDF, kindAudio, kindEPUB:
		return true
	case kindImage:
		return g.cfg.Images != nil
	case kindVideo:
		return g.cfg.FFmpeg != nil
	}
	return false
}

// Generate makes a thumbnail of src that fits in maxW x maxH (never
// enlarged), as JPEG for opaque pictures or PNG when there is
// transparency, and returns it with its content type.
func (g *Generator) Generate(ctx context.Context, mime string, src Source, maxW, maxH int) ([]byte, string, error) {
	if maxW <= 0 || maxH <= 0 || maxW > 4096 || maxH > 4096 {
		return nil, "", fmt.Errorf("preview: size %dx%d out of range", maxW, maxH)
	}
	ctx, cancel := context.WithTimeout(ctx, g.cfg.Timeout)
	defer cancel()
	switch kindOf(mime) {
	case kindImage:
		return g.fromImage(ctx, src, maxW, maxH)
	case kindVideo:
		if g.cfg.FFmpeg == nil {
			return nil, "", ErrUnsupported
		}
		return g.fromVideo(ctx, src, maxW, maxH)
	case kindPDF:
		return g.fromPDF(ctx, src, maxW, maxH)
	case kindAudio:
		return g.fromAudio(ctx, src, maxW, maxH)
	case kindEPUB:
		return g.fromEPUB(ctx, src, maxW, maxH)
	}
	return nil, "", ErrUnsupported
}

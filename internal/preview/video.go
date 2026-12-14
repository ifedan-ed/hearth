package preview

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image/png"
	"net"
	"net/http"
	"os/exec"
	"time"
)

// videoFormats are the only containers ffmpeg may open here. Without this
// list a file named .mp4 that is really an HLS playlist would make ffmpeg
// fetch whatever URLs (or local files) the playlist names.
const videoFormats = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,mpeg,mpegts,ogg"

// fromVideo takes a poster frame with ffmpeg. The file is not copied to
// disk first: it is served to ffmpeg on a one-off loopback address with
// range requests (serveLoopback), so ffmpeg reads only the parts it needs
// (the index, one frame) even of a large video on remote storage.
func (g *Generator) fromVideo(ctx context.Context, src Source, maxW, maxH int) ([]byte, string, error) {
	url, stop, err := serveLoopback(ctx, src)
	if err != nil {
		return nil, "", err
	}
	defer stop()

	// One second in avoids black opening frames; a shorter video gives no
	// frame there, so the first frame is the fallback.
	var lastErr error
	for _, at := range []string{"1", "0"} {
		out, err := g.ffmpegFrame(ctx, url, at, maxW, maxH)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			continue
		}
		if len(out) == 0 {
			continue
		}
		img, err := png.Decode(bytes.NewReader(out))
		if err != nil {
			return nil, "", fmt.Errorf("preview: ffmpeg output: %w", err)
		}
		return g.encode(img)
	}
	if lastErr == nil {
		lastErr = errors.New("no frame")
	}
	return nil, "", fmt.Errorf("preview: video: %w", lastErr)
}

// ffmpegFrame asks ffmpeg for one frame at `at` seconds, scaled to fit the
// box (never enlarged), as PNG on stdout.
func (g *Generator) ffmpegFrame(ctx context.Context, url, at string, maxW, maxH int) ([]byte, error) {
	scaleFilter := fmt.Sprintf("scale='min(%d,iw)':'min(%d,ih)':force_original_aspect_ratio=decrease", maxW, maxH)
	cmd := exec.CommandContext(ctx, g.cfg.FFmpegPath, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-protocol_whitelist", "http,tcp", "-format_whitelist", videoFormats,
		"-ss", at, "-i", url, "-frames:v", "1", "-vf", scaleFilter, "-f", "image2pipe", "-c:v", "png", "pipe:1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.String()
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("%w: %s", err, msg)
	}
	return stdout.Bytes(), nil
}

// serveLoopback serves src at a one-off address on 127.0.0.1 (a random
// path, so nothing else on the machine guesses it) until stop is called.
//
// Every request reads through its own reader. ffmpeg opens a second
// connection when it seeks (to an MP4's index at the end, a WebM's cues)
// and closes the first only once the second has answered; with one shared
// reader the first response held it while blocked on a full socket, the
// second waited for it, and a video larger than the socket's buffers hung
// until the time limit (2026-12-07: 458 videos' thumbnails, every WebM).
func serveLoopback(ctx context.Context, src Source) (url string, stop func(), err error) {
	// Opened once up front, so a file that cannot be read fails here, in
	// words, rather than as ffmpeg's "server returned 500".
	first, err := src.Open(ctx)
	if err != nil {
		return "", nil, err
	}
	first.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	token := make([]byte, 16)
	_, _ = rand.Read(token)
	path := "/" + hex.EncodeToString(token)
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != path {
			http.NotFound(w, req)
			return
		}
		r, err := src.Open(ctx)
		if err != nil {
			http.Error(w, "not readable", http.StatusInternalServerError)
			return
		}
		defer r.Close()
		http.ServeContent(w, req, "", time.Time{}, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	return "http://" + ln.Addr().String() + path, func() { srv.Close() }, nil
}

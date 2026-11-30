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
	"sync"
	"time"
)

// videoFormats are the only containers ffmpeg may open here. Without this
// list a file named .mp4 that is really an HLS playlist would make ffmpeg
// fetch whatever URLs (or local files) the playlist names.
const videoFormats = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,mpeg,mpegts,ogg"

// fromVideo takes a poster frame with ffmpeg. The file is not copied to
// disk first: it is served to ffmpeg on a one-off loopback address with
// range requests, so ffmpeg reads only the parts it needs (the index, one
// frame) even of a large video on remote storage.
func (g *Generator) fromVideo(ctx context.Context, src Source, maxW, maxH int) ([]byte, string, error) {
	r, err := src.Open(ctx)
	if err != nil {
		return nil, "", err
	}
	defer r.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", err
	}
	token := make([]byte, 16)
	_, _ = rand.Read(token)
	path := "/" + hex.EncodeToString(token)
	var mu sync.Mutex // ServeContent seeks the one reader; one request at a time
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != path {
			http.NotFound(w, req)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		http.ServeContent(w, req, "", time.Time{}, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	url := "http://" + ln.Addr().String() + path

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

// Package stickers turns a sticker file from someone else (a Telegram
// set's: internal/talk stickersets.go) into pictures Hearth can hand to
// any browser or phone: a WebP, animated when the sticker moves, and a
// small still of it for the picker. Nothing but the converted pictures
// is ever stored or served, so no client needs a Lottie player or a
// video decoder, and nothing a client loads is a stranger's bytes
// (docs/decisions.md, "Talk: sticker packs from Telegram").
//
// The three kinds of file, and what reads each:
//
//   - a still (WebP, or PNG in old sets): the picture engine
//     (internal/imageops), as every picture in Hearth;
//   - an animation (.tgs: a gzipped Lottie file): unpacked here with a
//     bound, then drawn and written by the picture engine (its lottie
//     command, ThorVG inside the engine's own confinement);
//   - a video (.webm: VP9, with or without transparency): ffmpeg, in
//     the jail (internal/confined: its job folder only, no network, no
//     other program), which decodes it and writes the animated WebP.
//
// Every file is hostile input, so each step is bounded (below) and a
// file over a bound, or one a reader refuses, is refused as a whole:
// Refused says why, and the import goes on without that sticker.
package stickers

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"hearth/internal/confined"
	"hearth/internal/imageops"
	"hearth/internal/telegram"
)

// The bounds. Telegram's own are tighter (512 pixels, three seconds,
// 512, 64 and 256 KB a file), so its sets pass with room to spare.
const (
	// Side is the longer side of an animated sticker as kept, in pixels;
	// StillSide of a still one (sharp on a dense screen at the 160
	// pixels a chat shows); ThumbSide of the picker's small still.
	Side      = 256
	StillSide = 320
	ThumbSide = 128
	// The largest file read of each kind, and the largest Lottie file
	// once unpacked.
	MaxStill     = 1 << 20
	MaxAnimation = 256 << 10
	MaxVideo     = 512 << 10
	MaxLottie    = 4 << 20
	// MaxSeconds is the longest animation or video accepted; FPS the
	// frames kept per second, so MaxFrames is the most a sticker has.
	MaxSeconds = 6
	FPS        = 30
	MaxFrames  = MaxSeconds * FPS
	// MaxBytes is the most a converted sticker may weigh, and MaxThumb
	// its small still.
	MaxBytes = 512 << 10
	MaxThumb = 64 << 10
)

// ffmpegFileMB is the largest file ffmpeg may write in its job folder.
const ffmpegFileMB = 16

// Refused is a sticker file that was not converted: over a bound, not
// what it says it is, or refused by its reader. The message is for the
// log and the tests, not for a screen.
type Refused struct{ Reason string }

func (r *Refused) Error() string { return "sticker refused: " + r.Reason }

func refuse(format string, a ...any) error { return &Refused{Reason: fmt.Sprintf(format, a...)} }

// Sticker is a converted sticker.
type Sticker struct {
	// Data is the WebP shown in a chat; Thumb the small still WebP the
	// picker shows.
	Data, Thumb   []byte
	Width, Height int
	Animated      bool
}

// Converter converts sticker files. Its work is for a person who waits
// on an import but runs in the background, so it takes the picture
// engine's batch copy (one job at a time, never a place a person's open
// picture needs) and one ffmpeg at a time.
type Converter struct {
	images *imageops.Engine
	ffmpeg *confined.Runner
}

// Config is what the converter runs on.
type Config struct {
	// Images is the picture engine (nil: nothing can be converted, and
	// New returns nil).
	Images *imageops.Engine
	// FFmpeg is the ffmpeg program ("": video stickers are refused). It
	// runs in the jail, which lets a program read nothing but its job
	// folder, so it must be a static build (the image's is).
	FFmpeg string
	// Jail is the jail program (cmd/hearth-jail); required with FFmpeg.
	Jail string
	// WorkDir is where ffmpeg's job folders are made ("": the system's
	// temporary folder).
	WorkDir string
}

// New makes the converter, or nil without a picture engine.
func New(cfg Config) (*Converter, error) {
	if cfg.Images == nil {
		return nil, nil
	}
	c := &Converter{images: cfg.Images.Batch()}
	if c.images == nil {
		return nil, errors.New("stickers: the picture engine's batch copy did not start")
	}
	if cfg.FFmpeg != "" {
		r, err := confined.New(confined.Config{Path: cfg.FFmpeg, Workers: 1, Timeout: 30 * time.Second, MemoryMB: 768, FileMB: ffmpegFileMB,
			WorkDir: cfg.WorkDir, Prefix: "hearth-sticker-", Jail: &confined.Jail{Program: cfg.Jail}})
		if err != nil {
			return nil, fmt.Errorf("stickers: ffmpeg: %w", err)
		}
		c.ffmpeg = r
	}
	return c, nil
}

// Videos says whether video stickers can be converted (ffmpeg is set).
func (c *Converter) Videos() bool { return c != nil && c.ffmpeg != nil }

// Convert converts one sticker file of the kind Telegram says it is
// (telegram.Still, Animated or Video). A *Refused error is the file's
// fault; any other is the server's (busy, stopping) and worth a retry.
func (c *Converter) Convert(ctx context.Context, kind string, data []byte) (Sticker, error) {
	var (
		s   Sticker
		err error
	)
	switch kind {
	case telegram.Still:
		s, err = c.still(ctx, data)
	case telegram.Animated:
		s, err = c.animation(ctx, data)
	case telegram.Video:
		s, err = c.video(ctx, data)
	default:
		return s, refuse("unknown kind %q", kind)
	}
	if err != nil {
		return Sticker{}, fileFault(ctx, err)
	}
	if s.Thumb, _, _, err = c.shrink(ctx, s.Data, ThumbSide, 80, MaxThumb); err != nil {
		return Sticker{}, fileFault(ctx, err)
	}
	if !isWebP(s.Data) || !isWebP(s.Thumb) || len(s.Data) > MaxBytes || s.Width < 1 || s.Height < 1 || s.Width > 512 || s.Height > 512 {
		return Sticker{}, refuse("the converted sticker is not a WebP within the bounds")
	}
	return s, nil
}

// fileFault sorts an error: what the engine or ffmpeg said of the file
// (and a file that ran a reader into its time limit) is a refusal; a
// stopped context or a busy engine is passed on.
func fileFault(ctx context.Context, err error) error {
	var (
		refused *Refused
		engine  *imageops.Error
	)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &refused):
		return err
	case errors.As(err, &engine):
		return refuse("%s", engine.Message)
	case errors.Is(err, imageops.ErrTimeout), errors.Is(err, imageops.ErrInput), errors.Is(err, confined.ErrTimeout):
		return refuse("%v", err)
	}
	return err
}

// isWebP and isPNG tell a file by its first bytes.
func isWebP(b []byte) bool {
	return len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP"
}

func isPNG(b []byte) bool { return bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) }

// shrink draws a picture again as a WebP of at most side pixels a side
// (never larger than it is) and max bytes, with nothing of the file's
// own details kept. An animated WebP gives its first frame.
func (c *Converter) shrink(ctx context.Context, data []byte, side, quality int, max int64) ([]byte, int, int, error) {
	res, err := c.images.Render(ctx, bytes.NewReader(data), imageops.Recipe{
		Ops:    []imageops.Op{{Op: imageops.OpResize, LongSide: side, NoEnlarge: true}},
		Output: imageops.Output{Format: imageops.WebP, Quality: quality, Metadata: imageops.KeepNone, MaxBytes: max},
	}, nil, 0)
	if err != nil {
		return nil, 0, 0, err
	}
	defer res.Close()
	out, err := io.ReadAll(io.LimitReader(res, max+1))
	if err != nil {
		return nil, 0, 0, err
	}
	return out, res.Width, res.Height, nil
}

// still converts a still sticker: decoded and written again by the
// picture engine, so what is kept is the engine's own WebP. Only WebP
// and PNG are sticker files; anything else the engine could read (an
// SVG, a HEIC) is refused before it gets there.
func (c *Converter) still(ctx context.Context, data []byte) (Sticker, error) {
	if len(data) > MaxStill {
		return Sticker{}, refuse("a still of %d bytes; at most %d", len(data), MaxStill)
	}
	if !isWebP(data) && !isPNG(data) {
		return Sticker{}, refuse("a still that is neither WebP nor PNG")
	}
	out, w, h, err := c.shrink(ctx, data, StillSide, 85, MaxBytes)
	return Sticker{Data: out, Width: w, Height: h}, err
}

// animation converts a .tgs: the gzip is opened here (Go's own reader,
// cut at MaxLottie, so a file that unpacks without end costs nothing),
// the Lottie file is drawn in the picture engine.
func (c *Converter) animation(ctx context.Context, data []byte) (Sticker, error) {
	if len(data) > MaxAnimation {
		return Sticker{}, refuse("an animation of %d bytes; at most %d", len(data), MaxAnimation)
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return Sticker{}, refuse("an animation that is not a .tgs (%v)", err)
	}
	lottie, err := io.ReadAll(io.LimitReader(zr, MaxLottie+1))
	if err != nil {
		return Sticker{}, refuse("an animation that does not unpack (%v)", err)
	}
	if len(lottie) > MaxLottie {
		return Sticker{}, refuse("an animation over %d bytes unpacked", MaxLottie)
	}
	a, err := c.images.Lottie(ctx, lottie, imageops.LottieSpec{MaxSide: Side, FPS: FPS, MaxFrames: MaxFrames, MaxSeconds: MaxSeconds, MaxBytes: MaxBytes, Quality: 75})
	if err != nil {
		return Sticker{}, err
	}
	return Sticker{Data: a.Data, Width: a.Width, Height: a.Height, Animated: a.Frames > 1}, nil
}

// ebml is how a WebM file starts.
var ebml = []byte{0x1a, 0x45, 0xdf, 0xa3}

// video converts a .webm with ffmpeg in the jail. ffmpeg is told
// exactly what the file is (a Matroska container, VP9 through libvpx,
// which alone reads the transparency), so it opens nothing else: no
// other demuxer or decoder, no address, no second file. It reads one
// second past the limit, so a video that is too long is seen and
// refused, not cut. A file too heavy at the first quality is written
// once more at a lower one.
func (c *Converter) video(ctx context.Context, data []byte) (Sticker, error) {
	switch {
	case c.ffmpeg == nil:
		return Sticker{}, refuse("video stickers need ffmpeg (FFMPEG_PATH)")
	case len(data) > MaxVideo:
		return Sticker{}, refuse("a video of %d bytes; at most %d", len(data), MaxVideo)
	case !bytes.HasPrefix(data, ebml):
		return Sticker{}, refuse("a video that is not a WebM")
	}
	for _, quality := range []int{70, 40} {
		out, err := c.ffmpegWebP(ctx, data, quality)
		if err != nil {
			return Sticker{}, err
		}
		w, h, frames, ms, ok := webpShape(out)
		switch {
		case !ok || w > Side || h > Side || frames > MaxFrames+FPS:
			return Sticker{}, refuse("ffmpeg's result is not a WebP of the size asked for")
		case ms > MaxSeconds*1000+100:
			// The length is the frames' times added up, not their
			// number: the encoder writes frames that do not differ as
			// one frame shown longer.
			return Sticker{}, refuse("a video longer than %d s", MaxSeconds)
		case len(out) <= MaxBytes:
			return Sticker{Data: out, Width: w, Height: h, Animated: frames > 1}, nil
		}
	}
	return Sticker{}, refuse("a video over %d bytes as a WebP", MaxBytes)
}

// ffmpegWebP runs ffmpeg once over the video, in a job folder of its
// own, and returns the animated WebP it wrote.
func (c *Converter) ffmpegWebP(ctx context.Context, data []byte, quality int) ([]byte, error) {
	d, err := c.ffmpeg.NewDir()
	if err != nil {
		return nil, err
	}
	defer d.Close()
	if err := d.Put("in.webm", bytes.NewReader(data), MaxVideo); err != nil {
		return nil, err
	}
	side := strconv.Itoa(Side)
	res, err := c.ffmpeg.Run(ctx, d, []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-threads", "1",
		"-protocol_whitelist", "file", "-f", "matroska", "-c:v", "libvpx-vp9", "-i", "in.webm",
		"-an", "-sn", "-dn", "-t", strconv.Itoa(MaxSeconds + 1),
		"-vf", "fps=" + strconv.Itoa(FPS) + ",scale=w=" + side + ":h=" + side + ":force_original_aspect_ratio=decrease",
		"-frames:v", strconv.Itoa(MaxFrames + FPS),
		"-c:v", "libwebp_anim", "-lossless", "0", "-q:v", strconv.Itoa(quality), "-compression_level", "3", "-loop", "0",
		"-f", "webp", "out.webp"}, nil, 1<<10)
	if err != nil {
		return nil, err
	}
	if res.Exit != nil {
		msg := res.Stderr
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, refuse("ffmpeg could not convert the video (%v: %s)", res.Exit, msg)
	}
	f, err := d.Open("out.webp")
	if err != nil {
		return nil, refuse("ffmpeg wrote no picture")
	}
	defer f.Close()
	// The whole file (the jail's file-size limit bounds it), so a file
	// too heavy can still be told from one too long.
	return io.ReadAll(io.LimitReader(f, ffmpegFileMB<<20))
}

// webpShape reads a WebP's canvas, how many frames it has and how long
// they are shown in all (milliseconds) from its chunks (RIFF: a
// four-letter name, a length, the bytes, padded to an even length),
// without decoding anything. A still WebP has one frame and no time.
func webpShape(b []byte) (w, h, frames, ms int, ok bool) {
	if !isWebP(b) {
		return 0, 0, 0, 0, false
	}
	for at := 12; at+8 <= len(b); {
		name, size := string(b[at:at+4]), int(binary.LittleEndian.Uint32(b[at+4:at+8]))
		body := at + 8
		if size < 0 || body+size > len(b) {
			return 0, 0, 0, 0, false
		}
		switch name {
		case "VP8X":
			if size < 10 {
				return 0, 0, 0, 0, false
			}
			// The canvas, each side less one, in three bytes.
			w = 1 + (int(b[body+4]) | int(b[body+5])<<8 | int(b[body+6])<<16)
			h = 1 + (int(b[body+7]) | int(b[body+8])<<8 | int(b[body+9])<<16)
		case "ANMF":
			// A frame: its place and size (12 bytes), then how long it
			// is shown, in three bytes.
			if size < 16 {
				return 0, 0, 0, 0, false
			}
			frames++
			ms += int(b[body+12]) | int(b[body+13])<<8 | int(b[body+14])<<16
		}
		at = body + size + size%2
	}
	if w == 0 {
		// No extended header: a plain still, whose size the engine reads
		// when it makes the small still.
		return 0, 0, 0, 0, false
	}
	return w, h, max(frames, 1), ms, true
}

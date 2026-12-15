package preview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"time"

	"hearth/internal/confined"
)

// videoFormats are the only containers ffmpeg may open here. Without this
// list a file named .mp4 that is really an HLS playlist would make ffmpeg
// fetch whatever URLs (or local files) the playlist names; the jail
// refuses those anyway, and this keeps ffmpeg from trying.
const videoFormats = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,mpeg,mpegts,ogg"

// The limits of one ffmpeg run. Not settings: they hold for every
// server alike, and a poster frame needs far less of each.
const (
	// ffmpegMemoryMB is the memory one run may take (RLIMIT_DATA): a 4K
	// HEVC frame decoded on two threads needs about 300 MB.
	ffmpegMemoryMB = 1024
	// ffmpegTimeout ends a run; the Generator's own limit (Config.Timeout)
	// usually ends it first.
	ffmpegTimeout = 30 * time.Second
	// ffmpegWorkers is how many run at once (the app's preview slots are
	// as many).
	ffmpegWorkers = 4
	// maxPNG bounds the frame ffmpeg writes (4096 x 4096 at most, the
	// largest size Generate makes).
	maxPNG = 96 << 20
	// maxVideoCopy is the largest video copied into memory when its store
	// cannot hand over a plain local file (VideoFile): S3, SMB and other
	// remote stores, and files sealed at rest. Larger ones there get no
	// poster frame (the loopback server that read them in ranges could
	// not be reached from the jail, which has no network).
	maxVideoCopy = 512 << 20
)

// FFmpeg is ffmpeg run in the jail (internal/confined): every run in a
// folder of its own, with no network, no file outside that folder, no
// process of its own and no part of Hearth's environment, under a memory
// cap and a time limit. Videos are files anyone can upload, and ffmpeg's
// many decoders are the widest door into the server a hostile file could
// try (docs/decisions.md, "ffmpeg in the jail"). There is no unjailed way
// to run it.
type FFmpeg struct{ r *confined.Runner }

// NewFFmpeg readies ffmpeg at path under the jail program jail
// (cmd/hearth-jail), making job folders in workDir ("" the system's temp
// folder). An empty path is no ffmpeg (nil, nil: video previews off); a
// missing jail is an error, never ffmpeg run without it. ffmpeg must be a
// static build: the jail lets it read no shared library.
func NewFFmpeg(path, jail, workDir string) (*FFmpeg, error) {
	if path == "" {
		return nil, nil
	}
	r, err := confined.New(confined.Config{Path: path, Workers: ffmpegWorkers, Timeout: ffmpegTimeout,
		MemoryMB: ffmpegMemoryMB, FileMB: 1, WorkDir: workDir, Prefix: "hearth-video-",
		Jail: &confined.Jail{Program: jail}})
	if err != nil {
		return nil, fmt.Errorf("preview: ffmpeg: %w", err)
	}
	return &FFmpeg{r: r}, nil
}

// VideoFile is a Source that can hand over the file itself, open, when it
// is on local disk (files' backendSource, FileSource): ffmpeg then reads
// it through the descriptor, seeking to the parts it needs, and nothing is
// copied. It returns nil, nil when the file is elsewhere.
type VideoFile interface {
	OpenFile(ctx context.Context) (*os.File, error)
}

// OpenFile opens the file (FileSource is always local).
func (f FileSource) OpenFile(context.Context) (*os.File, error) { return os.Open(f.Path) }

// fromVideo takes a poster frame with ffmpeg in the jail. The video is
// given to ffmpeg as its stdin, an open file it may seek in (the fd:
// protocol): the file itself when it is on local disk, otherwise a copy
// in memory (videoInput).
func (g *Generator) fromVideo(ctx context.Context, src Source, maxW, maxH int) ([]byte, string, error) {
	ff := g.cfg.FFmpeg
	d, err := ff.r.NewDir()
	if err != nil {
		return nil, "", err
	}
	defer d.Close()
	in, err := videoInput(ctx, src)
	if err != nil {
		return nil, "", err
	}
	defer in.Close()
	d.Input(in)

	// One second in avoids black opening frames; a shorter video gives no
	// frame there, so the first frame is the fallback.
	var lastErr error
	for _, at := range []string{"1", "0"} {
		// ffmpeg shares the descriptor's offset: each run reads from the
		// start, as a freshly opened file would.
		if _, err := in.Seek(0, io.SeekStart); err != nil {
			return nil, "", err
		}
		out, err := ff.frame(ctx, d, at, maxW, maxH)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			if errors.Is(err, confined.ErrTimeout) || errors.Is(err, confined.ErrBusy) {
				break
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

// videoInput is the video as an open file: the store's own when it is
// a plain file on local disk, else a copy in memory (memfd, never on
// disk: the bytes may be a file sealed at rest, opened for this), at most
// maxVideoCopy bytes.
func videoInput(ctx context.Context, src Source) (*os.File, error) {
	if vf, ok := src.(VideoFile); ok {
		f, err := vf.OpenFile(ctx)
		if err != nil {
			return nil, err
		}
		if f != nil {
			return f, nil
		}
	}
	if src.Size() > maxVideoCopy {
		return nil, fmt.Errorf("preview: a video of %d MB not on local disk is over the %d MB copied for a poster frame", src.Size()>>20, maxVideoCopy>>20)
	}
	r, err := src.Open(ctx)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	f, err := memFile("hearth-video")
	if err != nil {
		return nil, err
	}
	n, err := io.Copy(f, io.LimitReader(r, maxVideoCopy+1))
	if err == nil && n > maxVideoCopy {
		err = fmt.Errorf("over %d MB", maxVideoCopy>>20)
	}
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("preview: copying the video: %w", err)
	}
	return f, nil
}

// frame asks ffmpeg for one frame at `at` seconds, scaled to fit the box
// (never enlarged), as PNG on stdout. Only the first video stream is
// decoded (no audio, subtitles or data: fewer decoders touched), on two
// threads, so the memory cap holds for any size of video.
//
// The colour: a frame is converted to 8-bit RGB by swscale, which reads
// the stream's colour matrix. ffmpeg 9 reads a matrix marked "reserved"
// (some phones write it) as unspecified; 7.1 refused it ("Invalid color
// space", 2026-12-14).
func (f *FFmpeg) frame(ctx context.Context, d *confined.Dir, at string, maxW, maxH int) ([]byte, error) {
	scale := fmt.Sprintf("scale='min(%d,iw)':'min(%d,ih)':force_original_aspect_ratio=decrease", maxW, maxH)
	res, err := f.r.Run(ctx, d, []string{"-hide_banner", "-loglevel", "error", "-nostdin",
		"-protocol_whitelist", "fd", "-format_whitelist", videoFormats, "-threads", "2",
		"-ss", at, "-i", "fd:", "-map", "0:v:0", "-an", "-sn", "-dn", "-frames:v", "1", "-vf", scale,
		"-f", "image2pipe", "-c:v", "png", "pipe:1"}, nil, maxPNG)
	if err != nil {
		return nil, err
	}
	if res.Exit != nil {
		msg := res.Stderr
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("%w: %s", res.Exit, msg)
	}
	return res.Stdout, nil
}

package imageops

import (
	"bytes"
	"context"
	"errors"

	"hearth/internal/confined"
)

// LottieSpec bounds an animated sticker drawn from a Lottie animation
// (imageops/src/lottie.rs, Spec).
type LottieSpec struct {
	// MaxSide is the longer side of the result in pixels (16 to 512).
	MaxSide int
	// FPS is the frames drawn per second of the animation (1 to 60).
	FPS int
	// MaxFrames is the most frames drawn (1 to 300): a longer animation
	// is drawn with fewer frames a second.
	MaxFrames int
	// MaxSeconds is the longest animation accepted.
	MaxSeconds float64
	// MaxBytes is the most the WebP may weigh: the quality is lowered to
	// fit, and an animation that fits at none is refused.
	MaxBytes int64
	// Quality is the WebP quality tried first (1 to 100).
	Quality int
}

// Animated is an animated WebP the engine made.
type Animated struct {
	Data          []byte
	Width, Height int
	Frames        int
}

// Lottie draws a Lottie animation (its JSON, already unpacked) into an
// animated WebP that loops for ever. The animation is someone else's
// file: it is read only inside the engine's confinement, by a renderer
// built without file access or scripting, within spec's bounds and the
// engine's limits on memory and time.
func (e *Engine) Lottie(ctx context.Context, json []byte, spec LottieSpec) (Animated, error) {
	j, err := e.newJob()
	if err != nil {
		return Animated{}, err
	}
	defer j.Close()
	// Put directly, not stage: nothing here is an SVG to clean.
	if err := j.Put("in", bytes.NewReader(json), e.cfg.MaxInput); err != nil {
		if errors.Is(err, confined.ErrTooLarge) {
			return Animated{}, ErrInput
		}
		return Animated{}, err
	}
	rep, err := j.run(ctx, map[string]any{"cmd": "lottie", "output": map[string]any{"name": "out"}, "lottie": map[string]any{
		"max_side": spec.MaxSide, "fps": spec.FPS, "max_frames": spec.MaxFrames, "max_seconds": spec.MaxSeconds,
		"max_bytes": spec.MaxBytes, "quality": spec.Quality}})
	if err != nil {
		return Animated{}, err
	}
	if rep.Output == nil {
		return Animated{}, &Error{Message: "no animation came back"}
	}
	data, err := j.ReadFile("out")
	if err != nil {
		return Animated{}, err
	}
	return Animated{Data: data, Width: rep.Output.Width, Height: rep.Output.Height, Frames: rep.Output.Frames}, nil
}

package imageops

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"hearth/internal/telegram/tgtest"
)

// TestLottieBecomesAnimatedWebP: the engine draws a Lottie animation
// into an animated WebP at the size and frame count asked for, and
// refuses what is over the caller's bounds or is no animation, each with
// a reason (never a crash, never a file).
func TestLottieBecomesAnimatedWebP(t *testing.T) {
	e := engine(t, nil)
	ctx := t.Context()
	spec := LottieSpec{MaxSide: 256, FPS: 30, MaxFrames: 90, MaxSeconds: 6, MaxBytes: 512 << 10, Quality: 75}
	a, err := e.Lottie(ctx, tgtest.Lottie(30), spec)
	if err != nil {
		t.Fatal(err)
	}
	if a.Width != 256 || a.Height != 256 || a.Frames != 30 || !bytes.HasPrefix(a.Data, []byte("RIFF")) || bytes.Count(a.Data, []byte("ANMF")) != 30 {
		t.Fatalf("the animation: %dx%d, %d frames, %d bytes, %d frame chunks", a.Width, a.Height, a.Frames, len(a.Data), bytes.Count(a.Data, []byte("ANMF")))
	}
	if int64(len(a.Data)) > spec.MaxBytes {
		t.Fatalf("%d bytes, over the bound", len(a.Data))
	}
	// The square moves: the frames are not all one picture, and the
	// ground around it is transparent.
	if !bytes.Contains(a.Data, []byte("ALPH")) {
		t.Fatal("no transparency in the animation")
	}
	// Smaller, and with fewer frames than its length would give.
	small := spec
	small.MaxSide, small.MaxFrames = 64, 10
	if b, err := e.Lottie(ctx, tgtest.Lottie(30), small); err != nil || b.Width != 64 || b.Height != 64 || b.Frames != 10 {
		t.Fatalf("a small animation: %+v %v", b.Frames, err)
	}
	// Over a bound, or not an animation: a refusal with its reason.
	for name, tc := range map[string]struct {
		json []byte
		spec LottieSpec
		want string
	}{
		"too long":       {tgtest.Lottie(30 * 10), spec, "at most 6 s"},
		"too heavy":      {tgtest.Lottie(30), LottieSpec{MaxSide: 256, FPS: 30, MaxFrames: 90, MaxSeconds: 6, MaxBytes: 300, Quality: 75}, "at most 300"},
		"not JSON":       {[]byte("GIF89a"), spec, "not a Lottie animation"},
		"no layers":      {[]byte(`{"w":512,"h":512,"fr":30,"ip":0,"op":30,"layers":[]}`), spec, "nothing to draw"},
		"a huge canvas":  {bytes.Replace(tgtest.Lottie(30), []byte(`"w":512`), []byte(`"w":5000000`), 1), spec, "canvas"},
		"no time":        {bytes.Replace(tgtest.Lottie(30), []byte(`"fr":30`), []byte(`"fr":0`), 1), spec, "timing"},
		"settings":       {tgtest.Lottie(30), LottieSpec{MaxSide: 100000, FPS: 30, MaxFrames: 90, MaxSeconds: 6, MaxBytes: 1 << 20, Quality: 75}, "out of range"},
		"nested too far": {[]byte(strings.Repeat(`{"layers":[`, 5000)), spec, "not a Lottie animation"},
	} {
		_, err := e.Lottie(ctx, tc.json, tc.spec)
		var refused *Error
		if !errors.As(err, &refused) || !strings.Contains(refused.Message, tc.want) {
			t.Errorf("%s: %v (want a refusal naming %q)", name, err, tc.want)
		}
	}
	// And the engine still works.
	if _, err := e.Lottie(ctx, tgtest.Lottie(12), spec); err != nil {
		t.Fatal(err)
	}
}

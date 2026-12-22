// Package imageops is Hearth's picture engine as a Go API: what a
// picture is (Info), a small upright copy (Thumbnail), a list of
// operations applied to it and written in a chosen format (Render), and
// its details removed without touching its pixels (Strip).
//
// The work happens in hearth-image (imageops/ in this repository, Rust),
// one confined process per job (internal/confined, plus the engine's own
// Landlock and seccomp): decoding pictures from other people is an attack
// surface and never happens inside the server. This package is the only
// way in, so Files' editor and batch actions, previews, and later the
// Copilot's picture tools all ask for edits the same way: a Recipe of
// Ops, as data.
//
//	rec := imageops.Recipe{
//		Ops: []imageops.Op{
//			{Op: imageops.OpCrop, X: 0.1, Y: 0.1, W: 0.8, H: 0.8},
//			{Op: imageops.OpResize, Width: 1600, Fit: imageops.FitInside},
//		},
//		Output: imageops.Output{Format: imageops.WebP, Quality: 80, Metadata: imageops.KeepNoLocation},
//	}
//	res, err := engine.Render(ctx, src, rec, nil)
//
// Positions and sizes inside a picture (crops, boxes) are fractions of
// the picture as it is at that step, so an edit made on a preview applies
// unchanged to the full picture; output sizes are in pixels.
package imageops

import (
	"fmt"
	"math"
	"regexp"
	"strings"
)

// Operation names (Op.Op).
const (
	OpRotate     = "rotate"     // Turns quarter turns clockwise
	OpFlip       = "flip"       // Axis "h" or "v"
	OpStraighten = "straighten" // Degrees, -45 to 45; the picture is cut to stay full
	OpAngle      = "angle"      // Degrees, -180 to 180; the canvas grows and the corners take Fill
	OpCrop       = "crop"       // X, Y, W, H as fractions
	OpAdjust     = "adjust"     // Adjust's sliders
	OpRedact     = "redact"     // Rects filled with Color; the pixels are replaced
	OpOverlay    = "overlay"    // Layer, an SVG drawn over the whole picture
	OpWatermark  = "watermark"  // Watermark, a text or a picture from Files
	OpResize     = "resize"     // Percent, LongSide, or Width and/or Height with Fit
	OpPad        = "pad"        // RatioW:RatioH, the canvas widened or heightened, Fill around
	OpBorder     = "border"     // Border, a fraction of the shorter side, in Fill
)

// Fit says how Resize uses a width and height box.
const (
	FitInside  = "inside"  // keep proportions, fit the box
	FitExact   = "exact"   // take the box's shape
	FitCover   = "cover"   // keep proportions, fill the box, cut the rest at Position
	FitContain = "contain" // keep proportions, fit the box, Fill the rest, the picture at Position
)

// MaxSide is the largest side a resize may produce (imageops/src/resize.rs).
const MaxSide = 30000

// anchors are the positions of a watermark and of a cover cut.
const anchors = " tl tc tr cl c cr bl bc br "

// Op is one operation. Only the fields its kind names are read; Validate
// says which are wrong.
type Op struct {
	Op string `json:"op" enum:"rotate,flip,straighten,angle,crop,adjust,redact,overlay,watermark,resize,pad,border"`
	// rotate
	Turns int `json:"turns,omitempty" minimum:"0" maximum:"3"`
	// flip
	Axis string `json:"axis,omitempty" enum:"h,v,"`
	// straighten, angle
	Degrees float64 `json:"degrees,omitempty"`
	// crop
	X float64 `json:"x,omitempty"`
	Y float64 `json:"y,omitempty"`
	W float64 `json:"w,omitempty"`
	H float64 `json:"h,omitempty"`
	// adjust
	Adjust *Adjust `json:"adjust,omitempty"`
	// redact
	Rects []Rect `json:"rects,omitempty" maxItems:"500"`
	Color string `json:"color,omitempty" pattern:"^(#[0-9a-fA-F]{6})?$"`
	// overlay: the SVG text (sanitised before it reaches the engine).
	Layer string `json:"layer,omitempty" maxLength:"4000000"`
	// watermark
	Watermark *WatermarkSpec `json:"watermark,omitempty"`
	// resize: one of Percent, LongSide, or Width and/or Height (with Fit).
	Width    int     `json:"width,omitempty" minimum:"0" maximum:"30000"`
	Height   int     `json:"height,omitempty" minimum:"0" maximum:"30000"`
	Percent  float64 `json:"percent,omitempty" minimum:"0" maximum:"1000" doc:"Percent of the picture's size"`
	LongSide int     `json:"longSide,omitempty" minimum:"0" maximum:"30000" doc:"The longer side, in pixels"`
	Fit      string  `json:"fit,omitempty" enum:"inside,exact,cover,contain," doc:"For a width and height: fit inside (the default), take the box exactly, fill it and cut the rest, or fit inside and pad to the box"`
	Position string  `json:"position,omitempty" enum:"tl,tc,tr,cl,c,cr,bl,bc,br," doc:"cover: the part kept; contain and pad: where the picture sits (the middle by default)"`
	// Fill is the colour around the picture (contain, pad, border, the
	// corners of angle):
	// #rrggbb, or #rrggbbaa with transparency; white when empty.
	Fill string `json:"fill,omitempty" pattern:"^(#[0-9a-fA-F]{6}([0-9a-fA-F]{2})?)?$"`
	// pad: the ratio the canvas is widened or heightened to.
	RatioW float64 `json:"ratioW,omitempty" minimum:"0" maximum:"100"`
	RatioH float64 `json:"ratioH,omitempty" minimum:"0" maximum:"100"`
	// border: its width as a fraction of the shorter side (0.001 to 0.5).
	Border float64 `json:"border,omitempty" minimum:"0" maximum:"0.5"`
	// NoEnlarge never makes the picture larger than it is.
	NoEnlarge bool `json:"noEnlarge,omitempty"`
	// Sharpen gives a shrunk picture a light unsharp mask.
	Sharpen bool `json:"sharpen,omitempty"`
}

// Adjust holds the light and colour sliders, each -100 to 100 (sharpness
// 0 to 100); 0 leaves it alone. The formulas are in imageops/src/adjust.rs
// and mirrored by the editor's preview.
type Adjust struct {
	Exposure   float64 `json:"exposure"`
	Contrast   float64 `json:"contrast"`
	Highlights float64 `json:"highlights"`
	Shadows    float64 `json:"shadows"`
	Saturation float64 `json:"saturation"`
	Warmth     float64 `json:"warmth"`
	Sharpness  float64 `json:"sharpness"`
}

// Rect is a rectangle in fractions of the picture.
type Rect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// WatermarkSpec is a text or a picture placed on the picture.
type WatermarkSpec struct {
	Text string `json:"text,omitempty" maxLength:"200"`
	// File is a picture's file id in Files (the caller fetches it; the
	// engine gets the bytes).
	File int64 `json:"file,omitempty"`
	// Anchor: tl, tc, tr, cl, c, cr, bl, bc, br or tile.
	Anchor string `json:"anchor" enum:"tl,tc,tr,cl,c,cr,bl,bc,br,tile"`
	// Size is its width as a fraction of the picture's (0.02 to 1).
	Size    float64 `json:"size" minimum:"0.02" maximum:"1"`
	Opacity float64 `json:"opacity" minimum:"0" maximum:"1"`
	Color   string  `json:"color,omitempty" pattern:"^(#[0-9a-fA-F]{6})?$"`
}

// Formats a render can write. The last four are for converted copies
// only: they keep no details and no colour profile (the colours are made
// sRGB), GIF has 256 colours, and an icon holds the picture squared at
// 16 to 256 pixels (imageops/src/encode.rs).
const (
	JPEG = "jpeg"
	PNG  = "png"
	WebP = "webp"
	AVIF = "avif"
	GIF  = "gif"
	BMP  = "bmp"
	TIFF = "tiff"
	ICO  = "ico"
)

// HasQuality says whether a format's quality setting changes the file.
func HasQuality(format string) bool { return format == JPEG || format == WebP || format == AVIF }

// What a rendered copy keeps of the source's details (the colour profile
// is always kept).
const (
	KeepAll        = "all"         // camera, date and place
	KeepNoLocation = "no_location" // all but the place
	KeepNone       = "none"        // nothing
)

// Output is how the result is written.
type Output struct {
	Format   string `json:"format" enum:"jpeg,png,webp,avif,gif,bmp,tiff,ico"`
	Quality  int    `json:"quality,omitempty" minimum:"0" maximum:"100" doc:"1 to 100 (JPEG, WebP, AVIF); 0 means 85"`
	Metadata string `json:"metadata,omitempty" enum:"all,no_location,none," doc:"What of the picture's details to keep; empty keeps all"`
	// SRGB converts the colours from the picture's profile to sRGB and
	// leaves the profile out (AVIF always is: it is written without one).
	SRGB bool `json:"srgb,omitempty"`
	// MaxBytes is the most the file may weigh: the quality is lowered to
	// fit, then the picture made smaller if that is not enough.
	MaxBytes int64 `json:"maxBytes,omitempty" minimum:"0" maximum:"1073741824"`
}

// Recipe is a whole edit: the operations in order and the output.
type Recipe struct {
	Ops    []Op   `json:"ops" maxItems:"100"`
	Output Output `json:"output"`
	// StillOnly is set by the editor service. Other callers, such as
	// thumbnail and document tools, may intentionally read one frame.
	StillOnly bool `json:"-"`
}

var (
	hexColor  = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	fillColor = regexp.MustCompile(`^(#[0-9a-fA-F]{6}([0-9a-fA-F]{2})?)?$`)
)

func fraction(v float64) bool { return !math.IsNaN(v) && v >= 0 && v <= 1 }

// Validate checks an operation's fields for its kind.
func (o Op) Validate() error {
	bad := func(format string, a ...any) error { return fmt.Errorf("%s: "+format, append([]any{o.Op}, a...)...) }
	switch o.Op {
	case OpRotate:
		if o.Turns < 1 || o.Turns > 3 {
			return bad("turns must be 1 to 3")
		}
	case OpFlip:
		if o.Axis != "h" && o.Axis != "v" {
			return bad(`axis must be "h" or "v"`)
		}
	case OpStraighten:
		if math.IsNaN(o.Degrees) || math.Abs(o.Degrees) > 45 {
			return bad("degrees must be -45 to 45")
		}
	case OpAngle:
		if math.IsNaN(o.Degrees) || math.IsInf(o.Degrees, 0) || math.Abs(o.Degrees) > 180 {
			return bad("degrees must be -180 to 180")
		}
		if !fillColor.MatchString(o.Fill) {
			return bad("fill is #rrggbb or #rrggbbaa")
		}
	case OpCrop:
		if !fraction(o.X) || !fraction(o.Y) || !(o.W > 0 && o.W <= 1) || !(o.H > 0 && o.H <= 1) || o.X+o.W > 1.0001 || o.Y+o.H > 1.0001 {
			return bad("the rectangle must lie inside the picture")
		}
	case OpAdjust:
		if o.Adjust == nil {
			return bad("adjust is required")
		}
		a := o.Adjust
		for _, v := range []float64{a.Exposure, a.Contrast, a.Highlights, a.Shadows, a.Saturation, a.Warmth} {
			if math.IsNaN(v) || v < -100 || v > 100 {
				return bad("each slider is -100 to 100")
			}
		}
		if math.IsNaN(a.Sharpness) || a.Sharpness < 0 || a.Sharpness > 100 {
			return bad("sharpness is 0 to 100")
		}
	case OpRedact:
		if len(o.Rects) == 0 {
			return bad("at least one box")
		}
		for _, r := range o.Rects {
			if !fraction(r.X) || !fraction(r.Y) || !(r.W > 0 && r.W <= 1) || !(r.H > 0 && r.H <= 1) {
				return bad("each box must lie inside the picture")
			}
		}
		if o.Color != "" && !hexColor.MatchString(o.Color) {
			return bad("color is #rrggbb")
		}
	case OpOverlay:
		if strings.TrimSpace(o.Layer) == "" {
			return bad("the layer is empty")
		}
	case OpWatermark:
		w := o.Watermark
		if w == nil || (w.Text == "") == (w.File == 0) {
			return bad("a text or a picture")
		}
		if !(w.Size >= 0.02 && w.Size <= 1) || !fraction(w.Opacity) {
			return bad("size 0.02 to 1, opacity 0 to 1")
		}
		if w.Anchor != "tile" && !strings.Contains(anchors, " "+w.Anchor+" ") {
			return bad("unknown position %q", w.Anchor)
		}
		if w.Color != "" && !hexColor.MatchString(w.Color) {
			return bad("color is #rrggbb")
		}
	case OpResize:
		box := o.Width > 0 || o.Height > 0
		modes := 0
		for _, on := range []bool{o.Percent != 0, o.LongSide != 0, box} {
			if on {
				modes++
			}
		}
		if modes != 1 {
			return bad("one of: a percentage, the longest side, or a width and height")
		}
		if o.Width < 0 || o.Height < 0 || o.Width > MaxSide || o.Height > MaxSide || o.LongSide < 0 || o.LongSide > MaxSide {
			return bad("sizes are 1 to %d pixels", MaxSide)
		}
		if o.Percent != 0 && !(o.Percent > 0 && o.Percent <= 1000) {
			return bad("the percentage is more than 0 and at most 1000")
		}
		switch o.Fit {
		case "", FitInside:
		case FitExact, FitCover, FitContain:
			if o.Width <= 0 || o.Height <= 0 {
				return bad("this fit needs both a width and a height")
			}
		default:
			return bad(`fit is "inside", "exact", "cover" or "contain"`)
		}
		if o.Position != "" && ((o.Fit != FitCover && o.Fit != FitContain) || !strings.Contains(anchors, " "+o.Position+" ")) {
			return bad("a position is for cover or contain, one of tl, tc, tr, cl, c, cr, bl, bc, br")
		}
		if !fillColor.MatchString(o.Fill) {
			return bad("fill is #rrggbb or #rrggbbaa")
		}
	case OpPad:
		if !(o.RatioW > 0 && o.RatioH > 0 && o.RatioW <= 100 && o.RatioH <= 100) {
			return bad("a ratio of two numbers, each more than 0 and at most 100")
		}
		if o.Position != "" && !strings.Contains(anchors, " "+o.Position+" ") {
			return bad("unknown position %q", o.Position)
		}
		if !fillColor.MatchString(o.Fill) {
			return bad("fill is #rrggbb or #rrggbbaa")
		}
	case OpBorder:
		if !(o.Border >= 0.001 && o.Border <= 0.5) {
			return bad("the border is 0.001 to 0.5 of the shorter side")
		}
		if !fillColor.MatchString(o.Fill) {
			return bad("fill is #rrggbb or #rrggbbaa")
		}
	default:
		return fmt.Errorf("unknown operation %q", o.Op)
	}
	return nil
}

// Validate checks the whole recipe.
func (r Recipe) Validate() error {
	if len(r.Ops) > 100 {
		return fmt.Errorf("at most 100 operations")
	}
	for i, o := range r.Ops {
		if err := o.Validate(); err != nil {
			return fmt.Errorf("operation %d: %w", i+1, err)
		}
	}
	switch r.Output.Format {
	case JPEG, PNG, WebP, AVIF, GIF, BMP, TIFF:
	case ICO:
		if r.Output.MaxBytes != 0 {
			return fmt.Errorf("an icon's size is set by its sides, not a size limit")
		}
	default:
		return fmt.Errorf("unknown output format %q", r.Output.Format)
	}
	if r.Output.Quality < 0 || r.Output.Quality > 100 {
		return fmt.Errorf("quality is 1 to 100")
	}
	if r.Output.MaxBytes != 0 && r.Output.MaxBytes < 1024 {
		return fmt.Errorf("the size limit is at least 1 KB")
	}
	switch r.Output.Metadata {
	case "", KeepAll, KeepNoLocation, KeepNone:
	default:
		return fmt.Errorf("unknown metadata choice %q", r.Output.Metadata)
	}
	return nil
}

// Redacts reports whether the recipe redacts (the engine then keeps no
// details, whatever Output says).
func (r Recipe) Redacts() bool {
	for _, o := range r.Ops {
		if o.Op == OpRedact {
			return true
		}
	}
	return false
}

// Extension is the usual file name extension of a format.
func Extension(format string) string {
	if format == JPEG {
		return ".jpg"
	}
	return "." + format
}

// FormatOf is the render format a MIME type is written back in as a new
// version, or "" when it is not (HEIC, SVG; and GIF, TIFF and BMP, which
// the engine writes only as converted copies: a version must not lose a
// GIF's frames or a TIFF's pages and profile).
func FormatOf(mime string) string {
	switch strings.ToLower(mime) {
	case "image/jpeg", "image/jpg":
		return JPEG
	case "image/png":
		return PNG
	case "image/webp":
		return WebP
	case "image/avif":
		return AVIF
	}
	return ""
}

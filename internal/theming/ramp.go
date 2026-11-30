package theming

// Ramp is the brand ramp of Fluent 2 (docs/design-system.md, "Colour"):
// sixteen shades of the organisation's colour, Ramp[0] the darkest (Fluent's
// brand10) to Ramp[15] the palest (brand160), with the colour itself at
// brand80 (Ramp[7]). Fluent's own ramp is hand-tuned for its blue; a
// ramp for any colour an admin picks has to be computed, so the shades are
// the colour mixed toward black and the tints toward white in fixed steps,
// which keep its hue and give the same spacing whatever the colour.
type Ramp [16]rgb

// rampMix is how far each step is mixed toward black (negative) or white
// (positive), brand10 to brand160. The tints' steps narrow toward white,
// where the eye tells small differences apart (brand150 and brand160 are
// the hover and the rest of a selected row).
var rampMix = [16]float64{-0.80, -0.68, -0.58, -0.48, -0.36, -0.24, -0.12, 0, 0.12, 0.24, 0.36, 0.46, 0.56, 0.68, 0.82, 0.90}

// RampOf computes the ramp of a colour.
func RampOf(c rgb) Ramp {
	var r Ramp
	for i, t := range rampMix {
		switch {
		case t < 0:
			r[i] = c.mix(black, -t)
		default:
			r[i] = c.mix(white, t)
		}
	}
	return r
}

// Step is a ramp's shade by Fluent's number (10, 20, ... 160).
func (r Ramp) Step(n int) rgb { return r[n/10-1] }

// Hex is the ramp as #rrggbb strings, brand10 first (docs/design-system.md
// lists the default one).
func (r Ramp) Hex() [16]string {
	var out [16]string
	for i, c := range r {
		out[i] = c.hex()
	}
	return out
}

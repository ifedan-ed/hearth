package svgsafe

// The allow-lists: SVG 1.1 and 2's static drawing, as browsers and resvg
// draw it. Anything not named here is removed.

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// elements are written out (with their allowed attributes).
var elements = set(
	"svg", "g", "defs", "symbol", "use", "title", "desc", "switch", "view",
	"path", "rect", "circle", "ellipse", "line", "polyline", "polygon",
	"text", "tspan", "textPath",
	"linearGradient", "radialGradient", "stop", "pattern", "clipPath", "mask", "marker", "image", "style",
	"filter", "feBlend", "feColorMatrix", "feComponentTransfer", "feComposite", "feConvolveMatrix",
	"feDiffuseLighting", "feDisplacementMap", "feDistantLight", "feDropShadow", "feFlood",
	"feFuncA", "feFuncB", "feFuncG", "feFuncR", "feGaussianBlur", "feImage", "feMerge", "feMergeNode",
	"feMorphology", "feOffset", "fePointLight", "feSpecularLighting", "feSpotLight", "feTile", "feTurbulence",
)

// dropWithContent are removed with everything inside them: they run
// code, embed other documents, animate (an animation can turn an href
// into a script address) or hold editors' data.
var dropWithContent = set(
	"script", "foreignObject", "iframe", "embed", "object", "audio", "video", "canvas", "handler", "listener",
	"animate", "animateMotion", "animateTransform", "animateColor", "set", "mpath", "discard",
	"metadata", "cursor", "font", "font-face", "glyph", "missing-glyph", "hkern", "vkern", "color-profile",
)

// unwrap are removed but their content stays: a link's text and shapes
// are part of the drawing, the link is not.
var unwrap = set("a")

// attributes are the allowed attribute names (href, xml:space and
// style are handled on their own).
var attributes = set(
	// core and layout
	"id", "class", "style", "lang", "tabindex", "width", "height", "x", "y", "viewBox", "preserveAspectRatio",
	"version", "baseProfile", "transform", "x1", "y1", "x2", "y2", "cx", "cy", "r", "rx", "ry", "fx", "fy", "fr",
	"d", "points", "pathLength", "dx", "dy", "rotate", "textLength", "lengthAdjust", "startOffset", "method", "spacing", "side",
	"refX", "refY", "markerWidth", "markerHeight", "markerUnits", "orient",
	"gradientUnits", "gradientTransform", "spreadMethod", "offset",
	"patternUnits", "patternContentUnits", "patternTransform",
	"clipPathUnits", "maskUnits", "maskContentUnits", "filterUnits", "primitiveUnits",
	"requiredFeatures", "requiredExtensions", "systemLanguage", "role", "aria-label", "aria-hidden",
	// presentation
	"fill", "fill-opacity", "fill-rule", "stroke", "stroke-width", "stroke-opacity", "stroke-linecap",
	"stroke-linejoin", "stroke-miterlimit", "stroke-dasharray", "stroke-dashoffset", "opacity", "color",
	"color-interpolation", "color-interpolation-filters", "color-rendering", "display", "visibility", "overflow",
	"clip", "clip-path", "clip-rule", "mask", "filter", "marker", "marker-start", "marker-mid", "marker-end",
	"stop-color", "stop-opacity", "flood-color", "flood-opacity", "lighting-color",
	"font-family", "font-size", "font-size-adjust", "font-stretch", "font-style", "font-variant", "font-weight", "font",
	"text-anchor", "text-decoration", "text-rendering", "dominant-baseline", "alignment-baseline", "baseline-shift",
	"letter-spacing", "word-spacing", "writing-mode", "direction", "unicode-bidi", "white-space",
	"shape-rendering", "image-rendering", "paint-order", "vector-effect", "mix-blend-mode", "isolation",
	"transform-origin", "transform-box",
	// filters
	"in", "in2", "result", "mode", "type", "values", "operator", "k1", "k2", "k3", "k4", "stdDeviation", "edgeMode",
	"order", "kernelMatrix", "divisor", "bias", "targetX", "targetY", "kernelUnitLength", "preserveAlpha",
	"surfaceScale", "diffuseConstant", "specularConstant", "specularExponent", "scale", "xChannelSelector",
	"yChannelSelector", "azimuth", "elevation", "z", "pointsAtX", "pointsAtY", "pointsAtZ", "limitingConeAngle",
	"radius", "baseFrequency", "numOctaves", "seed", "stitchTiles", "tableValues", "slope", "intercept", "amplitude",
	"exponent",
	// style element
	"media",
)

// How many pixels a drawn PDF page may have, shared by every screen that
// draws pages on canvases of its own (the reader, Files' viewer; the PDF
// workspace gives pdf.js's viewer the same cap as maxCanvasPixels).
//
// A page drawn at the screen's density and a high zoom is huge: an A4
// page at zoom 3 on a 2x screen is about 37.7 million pixels, 150 MB of
// memory for one canvas. iPad Safari draws nothing at all past about 16.7
// million (it leaves the page blank), and desktop browsers spend hundreds
// of megabytes per page. So a canvas is never larger than MAX_PIXELS: a
// page that would be is drawn smaller and stretched to its place by CSS,
// a little soft at that zoom but always there, as pdf.js's own viewer does.

// MAX_PIXELS is the most pixels one page's canvas holds: 2^24, the
// workspace's maxCanvasPixels and the size iPad Safari still draws.
export const MAX_PIXELS = 2 ** 24

// drawScale is the scale to draw a page at (canvas pixels per PDF point):
// the shown scale times the screen's density, lowered so the canvas has
// at most max pixels. w and h are the page's size in points at scale 1.
export function drawScale(w: number, h: number, shown: number, dpr: number, max = MAX_PIXELS): number {
  const want = shown * dpr
  const pixels = w * want * h * want
  return pixels <= max ? want : Math.sqrt(max / (w * h))
}

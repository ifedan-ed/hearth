// A PDF page read dark keeps its pictures natural. The page's canvas is
// drawn as pdf.js draws it and turned dark by one CSS filter (reader.css:
// inverted, hue turned back, so text and drawings keep their colours'
// sense on a dark ground); a photo under that filter would turn into its
// negative. So each picture pdf.js placed on the page (its recorded
// image coordinates, RenderParameters.recordImages) is copied, as drawn,
// onto a small canvas of its own laid over the page outside the filter.
//
// Not every picture is a photo: a scanned page of print, or a diagram on
// white, is mostly light and colourless, and reads better dark with the
// rest of the page. Those are left to the filter (isPrint).
//
// The copies exist only while the page is read dark (they are made when a
// page is drawn dark, and CSS hides them otherwise), so a light reader
// draws and keeps exactly what it did before.

// SAMPLE is the side of the grid a picture is sampled on to tell print
// from photo: 32 x 32 points are enough, and cost one tiny read.
const SAMPLE = 32
// A picture smaller than this on screen (px, either side) is a mark, a
// bullet or a rule: it goes dark with the text around it.
const MIN_SIDE = 12
// A picture whose sampled points are this share light and grey is print.
const PRINT_SHARE = 0.7

let sampler: CanvasRenderingContext2D | null = null

// isPrint says whether a picture is print rather than a photo: most of it
// light paper and nearly without colour (a scan of text, a line drawing).
export function isPrint(px: Uint8ClampedArray): boolean {
  let paper = 0
  const n = px.length / 4
  for (let i = 0; i < px.length; i += 4) {
    const r = px[i], g = px[i + 1], b = px[i + 2]
    const hi = Math.max(r, g, b), lo = Math.min(r, g, b)
    // Light (above about 80 % luminance) and grey (channels within 10 %).
    if (0.299 * r + 0.587 * g + 0.114 * b > 205 && hi - lo < 26) paper++
  }
  return n > 0 && paper / n >= PRINT_SHARE
}

// samples reads a region of the drawn page on the small grid.
function samples(src: HTMLCanvasElement, x: number, y: number, w: number, h: number): Uint8ClampedArray {
  if (!sampler) {
    const c = document.createElement('canvas')
    c.width = c.height = SAMPLE
    sampler = c.getContext('2d', { willReadFrequently: true })
  }
  if (!sampler) return new Uint8ClampedArray(0)
  sampler.clearRect(0, 0, SAMPLE, SAMPLE)
  sampler.drawImage(src, x, y, w, h, 0, 0, SAMPLE, SAMPLE)
  return sampler.getImageData(0, 0, SAMPLE, SAMPLE).data
}

/**
 * keepPictures lays a natural copy of each photo on a drawn page over it,
 * and returns the copies (to free with the page). coords are pdf.js's
 * image coordinates: per picture three corners of its parallelogram
 * (the origin, the one along its height, the one along its width) as
 * fractions of the canvas, so they hold at any scale the page is drawn.
 */
export function keepPictures(page: HTMLCanvasElement, coords: ArrayLike<number> | null | undefined, into: HTMLElement): HTMLCanvasElement[] {
  const out: HTMLCanvasElement[] = []
  if (!coords?.length) return out
  const W = page.width, H = page.height
  for (let i = 0; i + 5 < coords.length; i += 6) {
    // The four corners in canvas pixels; the fourth closes the shape.
    const p = [[coords[i], coords[i + 1]], [coords[i + 2], coords[i + 3]], [coords[i + 4], coords[i + 5]]].map(([x, y]) => [x * W, y * H])
    p.push([p[1][0] + p[2][0] - p[0][0], p[1][1] + p[2][1] - p[0][1]])
    const xs = p.map((q) => q[0]), ys = p.map((q) => q[1])
    const x = Math.max(0, Math.floor(Math.min(...xs))), y = Math.max(0, Math.floor(Math.min(...ys)))
    const w = Math.min(W, Math.ceil(Math.max(...xs))) - x, h = Math.min(H, Math.ceil(Math.max(...ys))) - y
    if (w < MIN_SIDE || h < MIN_SIDE) continue
    if (isPrint(samples(page, x, y, w, h))) continue
    const c = document.createElement('canvas')
    c.width = w
    c.height = h
    const ctx = c.getContext('2d')
    if (!ctx) continue
    // Only the picture's own shape (a turned picture is not its box).
    ctx.beginPath()
    ctx.moveTo(p[0][0] - x, p[0][1] - y)
    ctx.lineTo(p[1][0] - x, p[1][1] - y)
    ctx.lineTo(p[3][0] - x, p[3][1] - y)
    ctx.lineTo(p[2][0] - x, p[2][1] - y)
    ctx.closePath()
    ctx.clip()
    ctx.drawImage(page, x, y, w, h, 0, 0, w, h)
    c.className = 'rpdf-keep'
    Object.assign(c.style, { left: `${(x / W) * 100}%`, top: `${(y / H) * 100}%`, width: `${(w / W) * 100}%`, height: `${(h / H) * 100}%` })
    // Over the page and its detail at a high zoom (Pdf.tsx puts that
    // right after the page), under the text layer, so selecting still
    // works on it.
    into.insertBefore(c, into.querySelector(':scope > .textLayer'))
    out.push(c)
  }
  return out
}

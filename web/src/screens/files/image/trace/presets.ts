// What a picture is traced as, and what the tracer is told for it
// (VTracer, @visioncortex/vtracer; its README says what each option is).
import { size } from '../../paths'

export type Kind = 'logo' | 'drawing' | 'photo'
export const KINDS: [Kind, string][] = [['logo', 'Logo'], ['drawing', 'Line drawing'], ['photo', 'Photo']]
// detail is 1 (few, smooth shapes) to 5 (many, close to the picture).
export type Settings = { kind: Kind; colours: number; detail: number }
export const START: Record<Kind, Settings> = {
  logo: { kind: 'logo', colours: 8, detail: 3 },
  drawing: { kind: 'drawing', colours: 2, detail: 3 },
  photo: { kind: 'photo', colours: 32, detail: 3 },
}

// grow lets a picture smaller than side be enlarged first, twice at most.
export type Job = { url: string; side: number; grow?: boolean; options: Record<string, unknown> }

// The longer side the picture is traced at: more pixels, finer edges and
// a longer wait. A line drawing keeps its thin lines only with more.
const SIDES = [512, 768, 1024, 1536, 2048]
const SPECKLE = [16, 12, 8, 4, 2]
const SMOOTH = [2.5, 1.75, 1, 0.75, 0.5]

export function jobFor(url: string, s: Settings): Job {
  const d = Math.min(5, Math.max(1, s.detail)) - 1
  const common = { mode: 'spline', filterSpeckle: SPECKLE[d], simplify: SMOOTH[d], optimize: 2 }
  switch (s.kind) {
    // Flat shapes cut to fit one another (cutout), from an enlarged copy:
    // stacked as a photo's are, or at a small logo's own size, the soft
    // edges of its pixels gave a circle dents.
    case 'logo': return { url, side: SIDES[Math.min(4, d + 1)], grow: true, options: { ...common, hierarchical: 'cutout', filterSpeckle: SPECKLE[d] * 2, maxColors: s.colours } }
    // Lines are found against what is around them, so a photo of paper in
    // uneven light still gives clean lines.
    case 'drawing': return { url, side: SIDES[Math.min(4, d + 1)], options: { ...common, clustering: 'bw', adaptive: true, filterSpeckle: SPECKLE[d] / 2 } }
    case 'photo': return { url, side: SIDES[Math.max(0, d - 1)] + 256, options: { preset: 'photo', ...common, maxColors: s.colours } }
  }
}

// From here on browsers and drawing programs open an SVG noticeably
// slowly, and past the second Hearth's own code view refuses it.
export const LARGE = 1024 * 1024
export const MOST = 16 * 1024 * 1024

// sizeWords is what the panel says of a result: its size, and when that is
// large or larger than the picture itself, that it is.
export function sizeWords(bytes: number, picture: number): { text: string; warning?: string } {
  const text = `SVG, ${size(bytes)}`
  if (bytes > MOST) return { text, warning: 'Too large to save. Use fewer colours or less detail.' }
  if (bytes > LARGE) return { text, warning: `Large: it may open slowly. The picture is ${size(picture)}.` }
  // Of small files it does not matter which is the larger.
  if (bytes > picture && bytes > 200 * 1024) return { text, warning: `Larger than the picture (${size(picture)}).` }
  return { text }
}

// The viewer's zoom and pan as plain arithmetic, apart from the DOM so it
// is tested on its own (zoom.test.ts). A view is a scale relative to the
// picture fitted in the stage (1 = fitted) and an offset of the picture's
// centre from the stage's centre, in screen pixels.

export type View = { scale: number; x: number; y: number }
export type Size = { w: number; h: number }

export const FIT: View = { scale: 1, x: 0, y: 0 }
export const MAX_SCALE = 12

// fitted is the size the picture is drawn at when it fits the stage
// (never enlarged past its own pixels).
export function fitted(pic: Size, stage: Size): Size {
  const k = Math.min(stage.w / pic.w, stage.h / pic.h, 1)
  return { w: pic.w * k, h: pic.h * k }
}

// clamp keeps the picture over the stage: zoomed in, its edges cannot
// pass the stage's; smaller than the stage, it stays centred.
export function clamp(v: View, pic: Size, stage: Size): View {
  const scale = Math.min(Math.max(v.scale, 1), MAX_SCALE)
  const f = fitted(pic, stage)
  const w = f.w * scale
  const h = f.h * scale
  const mx = Math.max(0, (w - stage.w) / 2)
  const my = Math.max(0, (h - stage.h) / 2)
  return { scale, x: Math.min(mx, Math.max(-mx, v.x)), y: Math.min(my, Math.max(-my, v.y)) }
}

// zoomAt changes the scale keeping the picture's point under (px, py)
// (stage coordinates, centre 0,0) where it is.
export function zoomAt(v: View, scale: number, px: number, py: number): View {
  const s = Math.min(Math.max(scale, 1), MAX_SCALE)
  const k = s / v.scale
  return { scale: s, x: px - (px - v.x) * k, y: py - (py - v.y) * k }
}

// toggle is a double tap: from fitted to 1:1 pixels (at least 2.5x) at
// the point; from any zoom back to fitted.
export function toggle(v: View, pic: Size, stage: Size, px: number, py: number): View {
  if (v.scale > 1.01) return FIT
  const f = fitted(pic, stage)
  const actual = pic.w / f.w
  return clamp(zoomAt(v, Math.max(2.5, Math.min(actual, MAX_SCALE)), px, py), pic, stage)
}

// pinch is two fingers moving: the scale follows the distance between
// them, the picture follows their midpoint.
export function pinch(start: View, a0: [number, number], b0: [number, number], a1: [number, number], b1: [number, number]): View {
  const d0 = Math.hypot(b0[0] - a0[0], b0[1] - a0[1]) || 1
  const d1 = Math.hypot(b1[0] - a1[0], b1[1] - a1[1])
  const m0: [number, number] = [(a0[0] + b0[0]) / 2, (a0[1] + b0[1]) / 2]
  const m1: [number, number] = [(a1[0] + b1[0]) / 2, (a1[1] + b1[1]) / 2]
  const z = zoomAt(start, start.scale * (d1 / d0), m0[0], m0[1])
  return { ...z, x: z.x + m1[0] - m0[0], y: z.y + m1[1] - m0[1] }
}

// Swipe is a one-finger gesture on a fitted picture: next, previous,
// close (down) or nothing.
export type Swipe = 'next' | 'prev' | 'close' | null

export function swipe(dx: number, dy: number, ms: number): Swipe {
  const fast = ms < 300
  if (Math.abs(dx) > Math.abs(dy)) {
    if (Math.abs(dx) > 80 || (fast && Math.abs(dx) > 30)) return dx < 0 ? 'next' : 'prev'
  } else if (dy > 120 || (fast && dy > 60)) return 'close'
  return null
}

// needsSharper says whether the picture is drawn larger than the copy on
// screen has pixels for (so the next, sharper copy should load).
export function needsSharper(v: View, pic: Size, stage: Size, loaded: Size, dpr: number): boolean {
  const f = fitted(pic, stage)
  return f.w * v.scale * dpr > loaded.w * 1.05
}

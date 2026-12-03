// A handwriting sample for the ink specs: the words "Garden plan" as a
// hand writes them, in strokes of points in a drawing's own units, each
// point's distance from the last standing for the hand's speed (slow at
// a stroke's ends and in tight turns, fast on long runs), and a pen's
// pressure that rises and falls along each stroke. Made up, the same on
// every run.
export type Pt = [number, number, number]

// curve samples a path (x, y of t in 0..1) with spacing that follows the
// speed a hand would have: slow at both ends, fast in the middle.
function curve(f: (t: number) => [number, number], n: number): Pt[] {
  const out: Pt[] = []
  for (let i = 0; i <= n; i++) {
    const u = i / n
    // Eased time: points bunch up at the ends (slow) and spread out in
    // the middle (fast).
    const t = u * u * (3 - 2 * u)
    const [x, y] = f(t)
    out.push([Math.round(x * 10) / 10, Math.round(y * 10) / 10, Math.round((0.35 + 0.45 * Math.sin(Math.PI * u)) * 100) / 100])
  }
  return out
}

// handwriting is the sample at (x0, y0), letters about h units tall.
export function handwriting(x0: number, y0: number, h = 40): Pt[][] {
  const k = h / 40
  const at = (x: number, y: number): [number, number] => [x0 + x * k, y0 + y * k]
  const strokes: Pt[][] = []
  // "Garden": a G, then a run of loops for a-r-d-e-n written joined.
  strokes.push(curve((t) => {
    const a = -0.3 + t * 2 * Math.PI * 0.95
    return t < 0.85 ? at(20 - 18 * Math.cos(a), 20 - 20 * Math.sin(a)) : at(20 + 30 * (t - 0.85) / 0.15, 22)
  }, 34))
  strokes.push(curve((t) => {
    const x = 44 + t * 150
    // Joined small letters: a loop every 25 units, half the cap height.
    const ph = t * 6 * 2 * Math.PI
    return at(x + 6 * Math.cos(ph), 30 - 9 * Math.sin(ph) - (t > 0.45 && t < 0.6 ? 18 * Math.sin((t - 0.45) / 0.15 * Math.PI) : 0))
  }, 120))
  // "plan": a p with its stem, then l-a-n joined.
  strokes.push(curve((t) => at(222 + 4 * t, 18 + 42 * t), 18))
  strokes.push(curve((t) => {
    const ph = t * 2 * Math.PI
    return at(232 + 10 * Math.cos(ph - Math.PI / 2) + 4, 26 + 9 * Math.sin(ph - Math.PI / 2) + 4)
  }, 26))
  strokes.push(curve((t) => {
    const x = 252 + t * 100
    const ph = t * 4 * 2 * Math.PI
    const tall = t < 0.2 ? 30 * Math.sin(t / 0.2 * Math.PI) : 0
    return at(x + 5 * Math.cos(ph), 30 - 8 * Math.sin(ph) - tall)
  }, 90))
  // A quick underline, drawn fast.
  strokes.push(curve((t) => at(10 + t * 340, 52 + 3 * Math.sin(t * Math.PI)), 16))
  return strokes
}

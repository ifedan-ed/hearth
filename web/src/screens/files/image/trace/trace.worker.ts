// Traces a picture into an SVG away from the page. The tracer (VTracer's
// own WebAssembly build) is fetched with the first picture and kept by
// the browser; the picture is decoded once per size, so changing the
// colours only traces again.
import wasmUrl from '@visioncortex/vtracer/pkg/vtracer_wasm_bg.wasm?url'
import { start, vectorize_rgba } from '@visioncortex/vtracer/pkg/vtracer_wasm.js'
import type { Job } from './presets'

export type Answer = { n: number; svg: Blob; shapes: number; width: number; height: number } | { n: number; error: string }

let ready: Promise<void> | null = null
const tracer = () => (ready ??= fetch(wasmUrl).then(async (r) => {
  if (!r.ok) throw new Error('The tracer could not be loaded')
  start(await WebAssembly.compile(await r.arrayBuffer()))
}).catch((e) => { ready = null; throw e }))

let kept: { key: string; pixels: Promise<ImageData> } | null = null
function pixels({ url, side, grow }: Job): Promise<ImageData> {
  const key = `${side} ${grow} ${url}`
  if (kept?.key !== key) kept = { key, pixels: read(url, side, grow ? 2 : 1) }
  return kept.pixels
}
async function read(url: string, side: number, most: number): Promise<ImageData> {
  const r = await fetch(url)
  if (!r.ok) throw new Error('The picture could not be read')
  const pic = await createImageBitmap(await r.blob())
  const k = Math.min(most, side / Math.max(pic.width, pic.height))
  const [w, h] = [Math.max(1, Math.round(pic.width * k)), Math.max(1, Math.round(pic.height * k))]
  const g = new OffscreenCanvas(w, h).getContext('2d', { willReadFrequently: true })!
  g.imageSmoothingQuality = 'high'
  g.drawImage(pic, 0, 0, w, h)
  pic.close()
  return g.getImageData(0, 0, w, h)
}

// Only the newest question is worth an answer: one asked while another is
// traced replaces any still waiting.
let next: { n: number; job: Job } | null = null
let busy = false
onmessage = ({ data }: MessageEvent<{ n: number; job: Job }>) => {
  next = data
  if (!busy) void work()
}
async function work() {
  busy = true
  while (next) {
    const { n, job } = next
    next = null
    try {
      const [p] = await Promise.all([pixels(job), tracer()])
      const svg = vectorize_rgba(new Uint8Array(p.data.buffer), p.width, p.height, job.options)
      postMessage({ n, svg: new Blob([svg], { type: 'image/svg+xml' }), shapes: svg.split('<path').length - 1, width: p.width, height: p.height } satisfies Answer)
    } catch (e) {
      kept = null
      postMessage({ n, error: e instanceof Error ? e.message : 'The picture could not be traced' } satisfies Answer)
    }
    // A question that came meanwhile is in the queue: let it in.
    await new Promise((r) => setTimeout(r))
  }
  busy = false
}

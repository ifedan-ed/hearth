// Draws the person over a blurred room or a picture (cover.ts has the
// camera). A frame comes in, the person is looked for in a small copy of
// that very frame, and the finished picture goes back; a frame that fails
// goes nowhere. The worker also keeps the time, as a hidden page's own
// timers nearly stand still.
import { finder, HEIGHT, WIDTH } from './person'
import { soften } from './soften'

// In: what to put behind the person (null blurs the room), or a frame
// (null: the camera had none yet). Out: 'ready' once the model is loaded,
// 'next' when a frame is wanted, or a finished picture.
export type In = { behind: ImageBitmap | null } | { frame: Picture | null }
export type Out = 'ready' | 'next' | Picture
// A video frame goes from here to there without being copied; Firefox knows
// it since version 130.
export type Picture = VideoFrame | ImageBitmap
const sizeOf = (p: Picture) => 'displayWidth' in p ? [p.displayWidth, p.displayHeight] : [p.width, p.height]

// EVERY: 15 frames a second at most. A computer that takes longer than
// half of that for one rests as long as it worked: fewer frames, and room
// for the call.
const EVERY = 1000 / 15

const say = (m: Out) => postMessage(m, { transfer: typeof m === 'string' ? [] : [m] })
const pen = (width: number, height: number, options?: CanvasRenderingContext2DSettings) =>
  new OffscreenCanvas(width, height).getContext('2d', options)!

const small = pen(WIDTH, HEIGHT, { willReadFrequently: true })
const mask = pen(WIDTH, HEIGHT)
const room = pen(WIDTH, HEIGHT)
const out = pen(1, 1)
let behind: ImageBitmap | null = null

function draw(frame: Picture): Picture {
  const [width, height] = sizeOf(frame)
  // The whole frame fits into the small one, whatever its shape; the rest
  // of that is black, which is no person.
  const scale = Math.min(WIDTH / width, HEIGHT / height)
  const w = Math.round(width * scale)
  const h = Math.round(height * scale)
  small.fillRect(0, 0, WIDTH, HEIGHT)
  small.drawImage(frame, 0, 0, w, h)
  const { data } = small.getImageData(0, 0, WIDTH, HEIGHT)
  const person = find(data)
  const cut = new ImageData(WIDTH, HEIGHT)
  for (let i = 0; i < person.length; i++) {
    // Less than a third sure is room, more than two thirds the person.
    person[i] = Math.min(1, Math.max(0, person[i] * 3 - 1))
    cut.data[i * 4 + 3] = person[i] * 255
  }
  mask.putImageData(cut, 0, 0)
  if (out.canvas.width !== width || out.canvas.height !== height) Object.assign(out.canvas, { width, height })
  out.globalCompositeOperation = 'copy'
  out.drawImage(mask.canvas, 0, 0, w, h, 0, 0, width, height)
  out.globalCompositeOperation = 'source-in'
  out.drawImage(frame, 0, 0)
  out.globalCompositeOperation = 'destination-over'
  if (behind) {
    // Filling the frame, its middle kept.
    const by = Math.max(width / behind.width, height / behind.height)
    out.drawImage(behind, (width - behind.width * by) / 2, (height - behind.height * by) / 2, behind.width * by, behind.height * by)
  } else {
    room.putImageData(new ImageData(soften(data, person, WIDTH, HEIGHT), WIDTH, HEIGHT), 0, 0)
    out.drawImage(room.canvas, 0, 0, w, h, 0, 0, width, height)
  }
  return 'VideoFrame' in globalThis ? new VideoFrame(out.canvas, { timestamp: performance.now() * 1000 }) : out.canvas.transferToImageBitmap()
}

// Frames come only once this said ready.
let find: Awaited<ReturnType<typeof finder>>
finder().then((f) => {
  find = f
  say('ready')
  // Thrown outside the promise, a failure reaches the page as the worker's.
}, (e: unknown) => setTimeout(() => { throw e }))

onmessage = ({ data }: MessageEvent<In>) => {
  if ('behind' in data) {
    behind?.close()
    behind = data.behind
    return
  }
  const from = performance.now()
  if (data.frame) {
    say(draw(data.frame))
    data.frame.close()
  }
  const took = performance.now() - from
  setTimeout(() => say('next'), Math.max(EVERY - took, took))
}

// Finds the person in a small picture: Google's selfie segmentation model
// in TensorFlow Lite, as WebAssembly on the processor (NOTICE says where
// both come from). No graphics chip is needed, so it gives the same answer
// everywhere. Runs in cover.worker.ts.
import modelUrl from './selfie_segmentation_landscape.tflite?url'
import wasmUrl from './tflite-simd.wasm?url'

// The size the model looks at.
export const WIDTH = 256
export const HEIGHT = 144

// The build shortened every name to a letter. These are the ones used, from
// the loader that came with it.
type Lite = {
  q: WebAssembly.Memory
  r: () => void // what C++ runs before anything else
  s: () => number // where the model goes
  t: () => number // where the picture goes: red, green, blue, each 0 to 1
  x: () => number // where the answer is: how surely each pixel is the person, 0 to 1
  B: (length: number) => number // reads the model; 0 is well
  C: () => number // looks; 0 is well
}

async function bytes(url: string) {
  const r = await fetch(url)
  if (!r.ok) throw new Error(`${url}: ${r.status}`)
  return r.arrayBuffer()
}

// finder loads the model and gives the function that looks at a picture's
// pixels (WIDTH by HEIGHT). Its answer is good until the next call.
export async function finder(): Promise<(pixels: Uint8ClampedArray) => Float32Array> {
  const [wasm, model] = await Promise.all([bytes(wasmUrl), bytes(modelUrl)])
  const view = () => new DataView(lite.q.buffer)
  const stop = () => { throw new Error('TensorFlow Lite stopped') }
  // What the program asks of its surroundings: a clock, more memory, and
  // an answer to printing (what it prints is dropped). It has no threads,
  // files or environment here.
  const { instance } = await WebAssembly.instantiate(wasm, { a: {
    a: stop, e: stop, i: stop, j: stop, o: stop,
    b: (name: number) => name === 30 ? 16384 : name === 84 ? 1 : -1, // sysconf: the page size, the processors
    c: (_file: number, parts: number, count: number, written: number) => {
      let n = 0
      for (let i = 0; i < count; i++) n += view().getUint32(parts + i * 8 + 4, true)
      view().setUint32(written, n, true)
      return 0
    },
    d: () => 6, f: () => 28, // threads: none
    g: (count: number, size: number) => {
      view().setUint32(count, 0, true)
      view().setUint32(size, 0, true)
      return 0
    },
    h: () => 0, k: () => 0, p: () => 0,
    l: (to: number, from: number, n: number) => void new Uint8Array(lite.q.buffer).copyWithin(to, from, from + n),
    m: (size: number) => {
      try {
        lite.q.grow(Math.ceil((size - lite.q.buffer.byteLength) / 65536))
        return 1
      } catch {
        return 0
      }
    },
    n: (_clock: number, at: number) => {
      const now = performance.now()
      view().setInt32(at, now / 1000, true)
      view().setInt32(at + 4, (now % 1000) * 1e6, true)
      return 0
    },
  } })
  const lite = instance.exports as unknown as Lite
  lite.r()
  new Uint8Array(lite.q.buffer).set(new Uint8Array(model), lite.s())
  if (lite.B(model.byteLength)) throw new Error('the model was not read')
  const size = WIDTH * HEIGHT
  return (pixels) => {
    const picture = new Float32Array(lite.q.buffer, lite.t(), size * 3)
    for (let i = 0, o = 0; o < picture.length; i += 4) {
      picture[o++] = pixels[i] / 255
      picture[o++] = pixels[i + 1] / 255
      picture[o++] = pixels[i + 2] / 255
    }
    if (lite.C()) throw new Error('the model did not run')
    return new Float32Array(lite.q.buffer, lite.x(), size)
  }
}

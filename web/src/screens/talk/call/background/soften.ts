// The blurred background, made from the same small picture the person was
// looked for in. Drawn up to the camera's size it is as soft as it should
// be, and costs the same whatever the camera. Only the room goes into it:
// each pixel counts by how surely it is not the person, or a person before
// a plain wall would glow.

// REACH of each pass, in pixels of a picture 144 high. Three passes of a
// plain mean are close to a round blur.
const REACH = 5
const PASSES = 3

// soften gives the blurred room as opaque pixels. person holds 0 to 1 for
// each pixel.
export function soften(pixels: Uint8ClampedArray, person: Float32Array, width: number, height: number): Uint8ClampedArray<ArrayBuffer> {
  const size = width * height
  let from = new Float32Array(size * 4)
  let to = new Float32Array(size * 4)
  for (let i = 0; i < size; i++) {
    // Never quite nothing, so that a person filling the picture leaves a
    // colour behind them.
    const room = 1 - person[i] + 0.001
    from[i * 4] = pixels[i * 4] * room
    from[i * 4 + 1] = pixels[i * 4 + 1] * room
    from[i * 4 + 2] = pixels[i * 4 + 2] * room
    from[i * 4 + 3] = room
  }
  for (let pass = 0; pass < PASSES; pass++) {
    for (let y = 0; y < height; y++) mean(from, to, y * width * 4, width, 4);
    [from, to] = [to, from]
    for (let x = 0; x < width; x++) mean(from, to, x * 4, height, width * 4);
    [from, to] = [to, from]
  }
  const out = new Uint8ClampedArray(size * 4)
  for (let i = 0; i < out.length; i += 4) {
    out[i] = from[i] / from[i + 3]
    out[i + 1] = from[i + 1] / from[i + 3]
    out[i + 2] = from[i + 2] / from[i + 3]
    out[i + 3] = 255
  }
  return out
}

// mean writes along one row or column the sum of the REACH pixels on both
// sides of each (soften divides by the weights, summed alike). Beyond the
// edge the last pixel goes on.
function mean(from: Float32Array, to: Float32Array, start: number, count: number, step: number) {
  const last = start + (count - 1) * step
  for (let c = 0; c < 4; c++) {
    let sum = from[start + c] * (REACH + 1)
    for (let i = 1; i <= REACH; i++) sum += from[Math.min(start + i * step, last) + c]
    for (let i = 0, at = start; i < count; i++, at += step) {
      to[at + c] = sum / (2 * REACH + 1)
      sum += from[Math.min(at + (REACH + 1) * step, last) + c] - from[Math.max(at - REACH * step, start) + c]
    }
  }
}

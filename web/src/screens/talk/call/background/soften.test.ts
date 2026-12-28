// The blurred room: soft, and with nothing of the person in it.
import { expect, it } from 'vitest'
import { soften } from './soften'

const W = 64
const H = 36
// picture is a blue room with a stripe in it, and a red person in the
// middle.
function picture() {
  const pixels = new Uint8ClampedArray(W * H * 4)
  const person = new Float32Array(W * H)
  for (let i = 0; i < W * H; i++) {
    const x = i % W
    const me = x >= 24 && x < 40
    person[i] = me ? 1 : 0
    pixels.set(me ? [255, 0, 0, 255] : x === 10 ? [0, 0, 255, 255] : [0, 0, 80, 255], i * 4)
  }
  return { pixels, person }
}
const at = (p: Uint8ClampedArray, x: number, y: number) => [...p.subarray((y * W + x) * 4, (y * W + x) * 4 + 4)]

it('keeps the person out of the room behind them', () => {
  const { pixels, person } = picture()
  const room = soften(pixels, person, W, H)
  for (const x of [0, 23, 40, 63]) expect(at(room, x, 18)[0]).toBeLessThan(5)
})

it('spreads what is in the room, to the edges too', () => {
  const { pixels, person } = picture()
  const room = soften(pixels, person, W, H)
  expect(at(room, 10, 0)[2]).toBeLessThan(120)
  expect(at(room, 6, 35)[2]).toBeGreaterThan(82)
  expect(at(room, 63, 0)).toEqual([0, 0, 80, 255])
})

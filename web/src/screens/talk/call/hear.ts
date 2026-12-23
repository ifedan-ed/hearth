// Hearing the microphone and trying the speaker, before a call
// (screens/meet/Ready.tsx) and in one (Devices.tsx). Neither records or
// sends anything.
import { chime } from '../../shared/chime'

// What Chromium gives of a track's sound, piece by piece (not in
// TypeScript's own list of browser features).
type Sound = { numberOfFrames: number; copyTo(to: Float32Array, o: { planeIndex: number; format: string }): void; close(): void }
type Processor = new (o: { track: MediaStreamTrack }) => { readable: ReadableStream<Sound> }

// loudness is a peak (0 to 1) as a place on the bar: 60 dB, the range
// from a quiet room to a loud voice, as the ear judges it.
export const loudness = (peak: number) => peak > 0 ? Math.min(1, Math.max(0, 1 + Math.log10(peak) / 3)) : 0

// listen tells how loud a microphone's track is, many times a second,
// until the function it gives is called. Chromium keeps an AudioContext
// silent until a press on the page, which would leave the bar still on a
// page just opened, so there the track's own samples are read; Firefox
// and Safari allow the AudioContext to a page that has the microphone.
export function listen(track: MediaStreamTrack, heard: (level: number) => void): () => void {
  let level = 0
  // Up at once, down gently, as a meter is read.
  const tell = (samples: Float32Array, n: number) => {
    let peak = 0
    for (let i = 0; i < n; i++) peak = Math.max(peak, Math.abs(samples[i]))
    heard(level = Math.max(loudness(peak), level * 0.92))
  }
  const Processor = (globalThis as { MediaStreamTrackProcessor?: Processor }).MediaStreamTrackProcessor
  if (Processor) {
    const reader = new Processor({ track }).readable.getReader()
    let samples = new Float32Array(1024)
    const read = async () => {
      for (;;) {
        const { value, done } = await reader.read()
        if (done) return
        const n = value.numberOfFrames
        if (samples.length < n) samples = new Float32Array(n)
        value.copyTo(samples.subarray(0, n), { planeIndex: 0, format: 'f32-planar' })
        value.close()
        tell(samples, n)
      }
    }
    // The track ended or the bar went: the reading is over.
    read().catch(() => {})
    return () => void reader.cancel().catch(() => {})
  }
  const ctx = new AudioContext()
  const analyser = ctx.createAnalyser()
  analyser.fftSize = 1024
  ctx.createMediaStreamSource(new MediaStream([track])).connect(analyser)
  void ctx.resume().catch(() => {})
  const samples = new Float32Array(analyser.fftSize)
  let frame = 0
  const read = () => {
    analyser.getFloatTimeDomainData(samples)
    tell(samples, samples.length)
    frame = requestAnimationFrame(read)
  }
  read()
  return () => {
    cancelAnimationFrame(frame)
    void ctx.close().catch(() => {})
  }
}

// testSound plays two notes from the speaker named (none or 'default':
// the browser's own choice). It fails when that speaker is gone, or when
// the computer has no sound at all, where a browser never starts.
export async function testSound(speaker?: string) {
  const ctx = new AudioContext()
  const el = new Audio()
  try {
    await Promise.race([ctx.resume(), new Promise((_, no) => setTimeout(() => no(new Error('no sound')), 3000))])
    const out = ctx.createMediaStreamDestination()
    el.srcObject = out.stream
    if (speaker && speaker !== 'default') await el.setSinkId(speaker)
    await el.play()
    // A speaker that was asleep swallows the first moment.
    await new Promise((r) => setTimeout(r, 150))
    chime(ctx, out)
    await new Promise((r) => setTimeout(r, 900))
  } finally {
    el.srcObject = null
    void ctx.close().catch(() => {})
  }
}

// The audio side of Dictate, free of the browser's audio objects so it can
// be tested: bringing the microphone's rate down to the 16 kHz speech
// models want, cutting the sound into pieces at pauses (voice activity
// detection), and packing a piece as WAV for the server.

/** The rate pieces are sent at: what speech models use, and a third of
 * the bytes of 48 kHz. */
export const RATE = 16000
/** One analysis frame: 20 ms. */
export const FRAME = RATE / 50
const FRAME_MS = 20

/**
 * Resampler brings audio from the microphone's rate down to RATE by
 * averaging the input samples that fall in each output sample (a box
 * filter, which also keeps most of the aliasing out). It keeps its place
 * between calls, as the microphone delivers audio in small blocks.
 */
export class Resampler {
  private readonly step: number
  private pos = 0
  private sum = 0
  private n = 0

  constructor(from: number) {
    if (from < RATE) throw new Error(`the microphone's rate (${from} Hz) is below ${RATE} Hz`)
    this.step = from / RATE
  }

  push(input: Float32Array): Float32Array {
    const out = new Float32Array(Math.ceil((input.length + this.pos) / this.step) + 1)
    let k = 0
    for (let i = 0; i < input.length; i++) {
      this.sum += input[i]
      this.n++
      this.pos += 1
      if (this.pos >= this.step) {
        out[k++] = this.sum / this.n
        this.sum = 0
        this.n = 0
        this.pos -= this.step
      }
    }
    return out.subarray(0, k)
  }
}

/** wav packs 16 kHz mono samples as a 16-bit PCM WAV file. */
export function wav(samples: Float32Array): Blob {
  const buf = new ArrayBuffer(44 + samples.length * 2)
  const v = new DataView(buf)
  const text = (at: number, s: string) => { for (let i = 0; i < s.length; i++) v.setUint8(at + i, s.charCodeAt(i)) }
  text(0, 'RIFF')
  v.setUint32(4, 36 + samples.length * 2, true)
  text(8, 'WAVE')
  text(12, 'fmt ')
  v.setUint32(16, 16, true) // the fmt chunk's size
  v.setUint16(20, 1, true) // PCM
  v.setUint16(22, 1, true) // mono
  v.setUint32(24, RATE, true)
  v.setUint32(28, RATE * 2, true) // bytes a second
  v.setUint16(32, 2, true) // bytes a sample
  v.setUint16(34, 16, true) // bits a sample
  text(36, 'data')
  v.setUint32(40, samples.length * 2, true)
  for (let i = 0; i < samples.length; i++) {
    const s = Math.max(-1, Math.min(1, samples[i]))
    v.setInt16(44 + i * 2, s < 0 ? s * 0x8000 : s * 0x7fff, true)
  }
  return new Blob([buf], { type: 'audio/wav' })
}

/** What the segmenter reports as speech comes and goes. */
export type SegmentEvent =
  /** Speech began: piece id. */
  | { kind: 'start'; id: number }
  /** The piece so far, to show its words grey while it is spoken. */
  | { kind: 'interim'; id: number; samples: Float32Array }
  /** The piece is over (a pause, or it grew too long): the whole of it,
   * and how much quiet after its last word was waited for (ms of audio):
   * the part of the delay before the piece could be sent. */
  | { kind: 'final'; id: number; samples: Float32Array; quietMs: number }
  /** What began was not speech (a click, a cough): forget it. */
  | { kind: 'drop'; id: number }

export type SegmenterOptions = {
  /** Sound kept from before speech began, so the first word's start is
   * not cut off. */
  preRollMs: number
  /** Loud frames in a row that count as speech beginning. */
  startMs: number
  /** Quiet that ends a piece. Shorter is quicker text; too short cuts
   * sentences at every breath. */
  endSilenceMs: number
  /** Quiet kept after the last word, so its end is not clipped. */
  tailMs: number
  /** Longest piece: longer speech is cut here, so text keeps coming
   * during a long sentence and a piece stays under the server's limit. */
  maxMs: number
  /** How often the piece so far is sent for its grey words. */
  interimEveryMs: number
  /** Least speech in a piece; less is dropped as noise. */
  minSpeechMs: number
  /** The quietest level (RMS) that may count as speech. */
  minLevel: number
  /** How far above the room's noise speech must be. */
  overNoise: number
  /** At first, only listen to the room: its noise is not known yet. */
  warmMs: number
}

export const defaultSegmenter: SegmenterOptions = {
  preRollMs: 300, startMs: 60, endSilenceMs: 500, tailMs: 200, maxMs: 15000, interimEveryMs: 1000,
  minSpeechMs: 200, minLevel: 0.01, overNoise: 2.5, warmMs: 300,
}

/** rms is a frame's loudness. */
export function rms(frame: Float32Array): number {
  let sum = 0
  for (let i = 0; i < frame.length; i++) sum += frame[i] * frame[i]
  return Math.sqrt(sum / frame.length)
}

/**
 * Segmenter is voice activity detection by loudness: a frame is speech
 * when it is louder than both minLevel and overNoise times the room's
 * noise (learned while nobody speaks). Speech begins after startMs of
 * it, and a piece ends after endSilenceMs of quiet. Loudness is enough
 * here: the browser's noise suppression has already taken out steady
 * noise, and a false start costs only a dropped piece.
 */
export class Segmenter {
  private readonly o: SegmenterOptions
  private noise = 0
  private recent: Float32Array[] = []
  private run = 0
  private id = 0
  private frames: Float32Array[] | null = null
  private quietMs = 0
  private speechMs = 0
  private nextInterim = 0
  private heardMs = 0

  constructor(options: Partial<SegmenterOptions> = {}) {
    this.o = { ...defaultSegmenter, ...options }
  }

  /** push takes one FRAME of audio heard at `now` (milliseconds). */
  push(frame: Float32Array, now: number): SegmentEvent[] {
    const level = rms(frame)
    this.heardMs += FRAME_MS
    const loud = this.heardMs > this.o.warmMs && level > Math.max(this.o.minLevel, this.noise * this.o.overNoise)
    if (!this.frames) return this.idle(frame, level, loud, now)
    const events: SegmentEvent[] = []
    this.frames.push(frame)
    if (loud) {
      this.quietMs = 0
      this.speechMs += FRAME_MS
    } else {
      this.quietMs += FRAME_MS
    }
    const length = this.frames.length * FRAME_MS
    if (this.quietMs >= this.o.endSilenceMs) {
      // Keep tailMs of the quiet, drop the rest.
      const drop = Math.floor((this.quietMs - this.o.tailMs) / FRAME_MS)
      events.push(this.end(this.frames.slice(0, this.frames.length - drop), this.quietMs))
      this.frames = null
      this.run = 0
      this.recent = []
    } else if (length >= this.o.maxMs) {
      // Too long: send what there is and carry straight on in a new piece.
      events.push(this.end(this.frames, 0))
      this.begin(now, [], events)
    } else if (now >= this.nextInterim) {
      this.nextInterim += this.o.interimEveryMs
      events.push({ kind: 'interim', id: this.id, samples: join(this.frames) })
    }
    return events
  }

  /** flush ends the piece being spoken, if any (Dictate was stopped). */
  flush(): SegmentEvent[] {
    if (!this.frames) return []
    const e = this.end(this.frames, this.quietMs)
    this.frames = null
    return [e]
  }

  private idle(frame: Float32Array, level: number, loud: boolean, now: number): SegmentEvent[] {
    this.recent.push(frame)
    if (this.recent.length > this.o.preRollMs / FRAME_MS) this.recent.shift()
    if (!loud) {
      // Learn the room's noise from the quiet, slowly.
      this.noise = this.noise === 0 ? level : this.noise * 0.95 + level * 0.05
      this.run = 0
      return []
    }
    this.run += FRAME_MS
    if (this.run < this.o.startMs) return []
    const events: SegmentEvent[] = []
    this.begin(now, this.recent, events)
    this.speechMs = this.run
    return events
  }

  private begin(now: number, frames: Float32Array[], events: SegmentEvent[]) {
    this.id++
    this.frames = [...frames]
    this.quietMs = 0
    this.speechMs = 0
    this.nextInterim = now + this.o.interimEveryMs
    events.push({ kind: 'start', id: this.id })
  }

  private end(frames: Float32Array[], quietMs: number): SegmentEvent {
    if (this.speechMs < this.o.minSpeechMs) return { kind: 'drop', id: this.id }
    return { kind: 'final', id: this.id, samples: join(frames), quietMs }
  }
}

function join(frames: Float32Array[]): Float32Array {
  const out = new Float32Array(frames.reduce((n, f) => n + f.length, 0))
  let at = 0
  for (const f of frames) {
    out.set(f, at)
    at += f.length
  }
  return out
}

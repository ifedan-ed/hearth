// Dictate's engine: the microphone, cut into pieces at pauses
// (audio.ts Segmenter), each piece sent to Hearth (POST
// /api/v1/dictate/transcribe, which asks the speech model through
// LiteLLM) and its text handed back in order. While a piece is spoken,
// the piece so far is sent every second for words to show grey; the
// piece's own answer replaces them in black.
//
// Nothing is recorded beyond the piece being spoken: each piece's audio is
// dropped once it is sent, and the server keeps none.
import { api, ApiError, type Schemas } from '../../api/client'
import { FRAME, Resampler, Segmenter, wav, type SegmentEvent } from './audio'

export type DictationHooks = {
  /** The grey words: everything heard but not yet final ("" for none). */
  interim(text: string): void
  /** A piece's final words, in the order spoken, and the time from the
   * end of its speech until they are handed over, in milliseconds (just
   * before they show). */
  final(text: string, delayMs: number): void
  /** Dictate stopped on an error; the message is for the person. */
  error(message: string): void
  /** The last piece is in after stop() (or an error): all done. */
  ended(): void
}

/** How long the audio context may take to start before Dictate says so. */
const RESUME_MS = 5000

/** What shows grey while a piece is spoken and nothing is back yet. */
export const HEARING = '…'

type Piece = { text: string; final: boolean }

/** micError says why the microphone could not be had, for the person. */
export function micError(e: unknown): string {
  const name = e instanceof DOMException ? e.name : ''
  if (name === 'NotAllowedError' || name === 'SecurityError') return 'Microphone access was refused. Allow it for this site in the browser to dictate.'
  if (name === 'NotFoundError' || name === 'OverconstrainedError') return 'No microphone was found.'
  if (name === 'NotReadableError') return 'The microphone is in use by another app.'
  if (!navigator.mediaDevices?.getUserMedia) return 'This browser cannot record here (it needs https).'
  return `The microphone could not be started: ${e instanceof Error ? e.message : String(e)}`
}

/**
 * Dictation is one run of the microphone, from start() to stop(),
 * cancel() or an error. Build it in a click handler: browsers allow audio
 * to start only from one.
 */
export class Dictation {
  private readonly ctx: AudioContext
  private stream: MediaStream | null = null
  private node: AudioWorkletNode | null = null
  private readonly segmenter = new Segmenter()
  private resampler: Resampler | null = null
  private carry = new Float32Array(0)
  private readonly pieces = new Map<number, Piece>()
  private interimBusy = false
  /** The finals, chained so they land in the order spoken. */
  private queue: Promise<void> = Promise.resolve()
  private live = true
  private failed = false
  /** Set by cancel(): nothing more is handed over, and the requests out
   * are stopped through this. */
  private readonly aborts = new AbortController()

  constructor(private readonly hooks: DictationHooks) {
    // Made here, in the click, so the browser lets it run.
    this.ctx = new AudioContext()
  }

  /** start asks for the microphone and begins listening; it throws with a
   * message for the person when the microphone cannot be had. */
  async start(): Promise<void> {
    try {
      this.stream = await navigator.mediaDevices.getUserMedia({
        audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true },
      })
    } catch (e) {
      void this.ctx.close()
      throw new Error(micError(e))
    }
    try {
      await this.connect(this.stream)
    } catch (e) {
      // The microphone is never left on after a start that failed.
      this.live = false
      this.release()
      throw e instanceof Error ? e : new Error(String(e))
    }
  }

  /** connect runs the microphone's sound into the capture worklet. Stopped
   * or cancelled while a step was waited for, it lets go of what there is
   * and goes no further. */
  private async connect(stream: MediaStream) {
    if (!this.live) return this.release()
    await this.ctx.audioWorklet.addModule(new URL('./capture.worklet.js', import.meta.url))
    if (!this.live) return this.release()
    if (this.ctx.state === 'suspended') await this.resumed()
    if (!this.live) return this.release()
    this.resampler = new Resampler(this.ctx.sampleRate)
    const source = this.ctx.createMediaStreamSource(stream)
    this.node = new AudioWorkletNode(this.ctx, 'hearth-capture')
    this.node.port.onmessage = (m: MessageEvent<Float32Array>) => this.heard(m.data)
    source.connect(this.node)
  }

  /** resumed waits for the audio context to run. A browser that will not
   * start audio here (no sound device, or no press on this page that it
   * counts: Office's press is in the editor's frame) keeps the promise
   * waiting for ever, and Dictate sat at "starting" with the microphone
   * on; after RESUME_MS it is an error the person sees instead. */
  private async resumed() {
    let timer: ReturnType<typeof setTimeout> | undefined
    const late = new Promise<never>((_, reject) => {
      timer = setTimeout(() => reject(new Error('The browser did not start recording. Click the page, then try again.')), RESUME_MS)
    })
    try {
      await Promise.race([this.ctx.resume(), late])
    } finally {
      clearTimeout(timer)
    }
  }

  /** stop ends listening; the piece being spoken is still sent, and
   * ended() comes when its words are in. */
  stop() {
    if (!this.live) return
    this.live = false
    for (const e of this.segmenter.flush()) this.handle(e)
    this.release()
    void this.queue.then(() => this.hooks.ended())
  }

  /** cancel ends at once: the microphone is let go, the pieces not yet
   * recognised are dropped (their requests stopped), no more words are
   * handed over, and ended() comes now. For a close, where the person no
   * longer wants the words still on their way. */
  cancel() {
    if (this.aborts.signal.aborted) return
    this.aborts.abort()
    const wasRunning = this.live && !this.failed
    this.live = false
    this.release()
    this.pieces.clear()
    // After stop() or an error, ended() is (or was) the queue's to call.
    if (wasRunning) this.hooks.ended()
  }

  private release() {
    this.node?.port.close()
    this.node?.disconnect()
    this.stream?.getTracks().forEach((t) => t.stop())
    if (this.ctx.state !== 'closed') void this.ctx.close()
  }

  /** heard takes a block from the microphone, in 20 ms frames at 16 kHz. */
  private heard(block: Float32Array) {
    if (!this.live || !this.resampler) return
    const now = performance.now()
    const more = this.resampler.push(block)
    const all = new Float32Array(this.carry.length + more.length)
    all.set(this.carry)
    all.set(more, this.carry.length)
    let at = 0
    for (; at + FRAME <= all.length; at += FRAME) {
      for (const e of this.segmenter.push(all.slice(at, at + FRAME), now)) this.handle(e)
    }
    this.carry = all.slice(at)
  }

  private handle(e: SegmentEvent) {
    switch (e.kind) {
      case 'start':
        this.pieces.set(e.id, { text: '', final: false })
        break
      case 'drop':
        this.pieces.delete(e.id)
        break
      case 'interim':
        this.sendInterim(e.id, e.samples)
        break
      case 'final': {
        const piece = this.pieces.get(e.id)
        if (!piece) return
        piece.final = true
        // The delay from the end of speech: the quiet waited for (audio,
        // so exact) plus the time from here to the words being in.
        const sent = performance.now()
        const answer = this.transcribe(e.samples)
        this.queue = this.queue.then(async () => {
          const text = await answer.catch((err: unknown) => this.fail(err))
          if (this.aborts.signal.aborted) return
          this.pieces.delete(e.id)
          if (text !== null && !this.failed) this.hooks.final(text, e.quietMs + performance.now() - sent)
          this.show()
        })
      }
    }
    this.show()
  }

  /** The piece so far, for its grey words; one at a time, skipped while
   * one is out (the next second's brings it up to date). One that fails
   * is passed over: only a piece's final words lost end the dictation. */
  private sendInterim(id: number, samples: Float32Array) {
    if (this.interimBusy) return
    this.interimBusy = true
    this.transcribe(samples).then((text) => {
      if (this.aborts.signal.aborted) return
      const piece = this.pieces.get(id)
      if (piece && text) {
        piece.text = text
        this.show()
      }
    }, () => {}).finally(() => { this.interimBusy = false })
  }

  private async transcribe(samples: Float32Array): Promise<string> {
    const out = await api<Schemas['Transcript']>('POST', '/dictate/transcribe', undefined, { raw: wav(samples), type: 'audio/wav', signal: this.aborts.signal })
    return out.text
  }

  /** show hands the grey words to the field: every piece not yet final
   * in order, and a mark for one still being heard with no words yet. */
  private show() {
    if (this.failed) return
    const parts = [...this.pieces.values()].map((p) => p.text || HEARING)
    this.hooks.interim(parts.join(' '))
  }

  /** fail stops everything on the first error and says why, once. */
  private fail(err: unknown): null {
    if (this.failed || this.aborts.signal.aborted) return null
    this.failed = true
    this.live = false
    this.release()
    this.pieces.clear()
    this.hooks.interim('')
    const msg = err instanceof ApiError ? err.message : 'Dictate could not reach the server.'
    this.hooks.error(msg)
    this.hooks.ended()
    return null
  }
}

// Recording a voice message (docs/plans/talk.md, section 4b): the
// microphone's sound through the browser's MediaRecorder (Opus in WebM,
// or AAC in MP4 where WebM is not recorded, as in Safari), its loudness
// sampled as it comes for the waveform, then sealed on the device into the
// chat like any attachment and sent with its length and waveform. Its own
// chunk, fetched when the microphone is first pointed at or pressed.
import { useEffect, useRef, useState } from 'react'
import { csrfToken } from '../../api/client'
import { IconButton, toast } from '../../ui/ui'
import { call } from './crypt'
import { send } from './store'
import { clock } from './media/Voice'

// MAX_SECONDS: a voice message stops itself after ten minutes.
const MAX_SECONDS = 600
// BARS is the waveform's number of steps, as the message carries it.
const BARS = 48

function recordType(): string {
  for (const t of ['audio/webm;codecs=opus', 'audio/webm', 'audio/mp4']) if (typeof MediaRecorder !== 'undefined' && MediaRecorder.isTypeSupported(t)) return t
  return ''
}

// waveOf squeezes the loudness samples into BARS steps, as base64 bytes
// (0 to 255), scaled to the loudest.
export function waveOf(samples: number[]): string {
  const out = new Uint8Array(BARS)
  if (samples.length) {
    const top = Math.max(...samples, 0.01)
    for (let i = 0; i < BARS; i++) {
      const from = Math.floor((i * samples.length) / BARS)
      const to = Math.max(from + 1, Math.floor(((i + 1) * samples.length) / BARS))
      out[i] = Math.round((Math.max(...samples.slice(from, to)) / top) * 255)
    }
  }
  return btoa(String.fromCharCode(...out))
}

// Recorder takes the composer's place while recording: the time, the
// level, Cancel and Send.
export function Recorder({ room, thread = 0, onDone }: { room: number; thread?: number; onDone: () => void }) {
  const [seconds, setSeconds] = useState(0)
  const [level, setLevel] = useState(0)
  const rec = useRef<{ mr: MediaRecorder; stream: MediaStream; ctx: AudioContext; chunks: Blob[]; samples: number[]; started: number; keep: boolean } | null>(null)
  useEffect(() => {
    let live = true
    let tick: ReturnType<typeof setInterval> | undefined
    void (async () => {
      try {
        const stream = await navigator.mediaDevices.getUserMedia({ audio: true })
        if (!live) return stream.getTracks().forEach((t) => t.stop())
        const type = recordType()
        const mr = new MediaRecorder(stream, type ? { mimeType: type } : undefined)
        // A browser may make an AudioContext suspended when it is not
        // made in a tap (this runs after the microphone's prompt, as
        // iPhone Safari's autoplay rule has it), and a suspended one
        // measures silence, a flat waveform; a page recording the
        // microphone may start it.
        const ctx = new AudioContext()
        void ctx.resume()
        const an = ctx.createAnalyser()
        an.fftSize = 512
        ctx.createMediaStreamSource(stream).connect(an)
        const buf = new Uint8Array(an.fftSize)
        const r = { mr, stream, ctx, chunks: [] as Blob[], samples: [] as number[], started: Date.now(), keep: false }
        rec.current = r
        mr.ondataavailable = (e) => e.data.size && r.chunks.push(e.data)
        mr.onstop = () => void finish(r)
        mr.start(250)
        tick = setInterval(() => {
          an.getByteTimeDomainData(buf)
          let peak = 0
          for (const v of buf) peak = Math.max(peak, Math.abs(v - 128) / 128)
          r.samples.push(peak)
          setLevel(peak)
          const s = (Date.now() - r.started) / 1000
          setSeconds(s)
          if (s >= MAX_SECONDS) stop(true)
        }, 100)
      } catch {
        toast('The microphone is not available')
        onDone()
      }
    })()
    return () => {
      live = false
      clearInterval(tick)
      const r = rec.current
      if (r && r.mr.state !== 'inactive') {
        r.keep = false
        r.mr.stop()
      }
    }
  }, [])
  // finish seals and sends what was recorded, if it is to be kept.
  const finish = async (r: NonNullable<typeof rec.current>) => {
    r.stream.getTracks().forEach((t) => t.stop())
    void r.ctx.close()
    if (!r.keep) return
    const mime = (r.mr.mimeType || 'audio/webm').split(';')[0]
    const bytes = new Uint8Array(await new Blob(r.chunks, { type: mime }).arrayBuffer())
    const dur = Math.max(1, Math.round((Date.now() - r.started) / 1000))
    try {
      const { id, key } = await call('sealFile', { room, bytes, csrf: csrfToken() })
      await send(room, '', { voice: { id, key, mime, dur, wave: waveOf(r.samples) } }, undefined, thread)
    } catch (e) {
      toast(e instanceof Error ? e.message : 'The voice message was not sent')
    }
  }
  const stop = (keep: boolean) => {
    const r = rec.current
    if (r && r.mr.state !== 'inactive') {
      r.keep = keep
      r.mr.stop()
    }
    onDone()
  }
  return (
    <div className="talk-recorder" role="group" aria-label="Recording">
      <IconButton icon="trash" label="Cancel recording" onClick={() => stop(false)} />
      <span className="talk-rec-dot" aria-hidden />
      <span className="talk-voice-time" role="timer">{clock(seconds)}</span>
      <span className="talk-rec-level" aria-hidden><span style={{ transform: `scaleX(${Math.min(1, level * 2)})` }} /></span>
      <IconButton icon="send" label="Send voice message" className="icon-btn talk-send" onClick={() => stop(true)} />
    </div>
  )
}

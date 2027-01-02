// Recording a voice message (docs/plans/talk.md, section 4b): the
// microphone's sound through the browser's MediaRecorder (AAC in MP4
// first, WebM where MP4 is not recorded: voicetype.ts), its loudness
// sampled as it comes for the waveform, then sealed on the device into the
// chat like any attachment and sent with its length and waveform. Its own
// chunk, fetched when the microphone is first pointed at or pressed.
import { useEffect, useRef, useState } from 'react'
import { csrfToken } from '../../api/client'
import { IconButton, toast } from '../../ui/ui'
import { call } from './crypt'
import { send } from './store'
import { clock } from './media/Voice'
import { recordType } from './voicetype'
import './voice.css'

// MAX_SECONDS: a voice message stops itself after ten minutes.
const MAX_SECONDS = 600
// BARS is the waveform's number of steps, as the message carries it.
const BARS = 48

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

type Recording = {
  mr: MediaRecorder; stream: MediaStream; ctx: AudioContext; chunks: Blob[]; samples: number[]; started: number; tick?: ReturnType<typeof setInterval>
  // secs: its length, once stopped. keep: Send (or not, Cancel) was
  // pressed; neither when the microphone went away by itself.
  secs: number; keep?: boolean
}

// Recorder takes the composer's place while recording: the time, the
// level, Cancel and Send. It goes once the message is in the chat: one
// that could not be stored, or whose microphone went away, can still be
// sent.
export function Recorder({ room, thread = 0, onDone }: { room: number; thread?: number; onDone: () => void }) {
  const [seconds, setSeconds] = useState(0)
  const [level, setLevel] = useState(0)
  const [state, setState] = useState<'recording' | 'sending' | 'stopped'>('recording')
  const rec = useRef<Recording | null>(null)
  useEffect(() => {
    let live = true
    let stream: MediaStream | undefined
    void (async () => {
      try {
        stream = await navigator.mediaDevices.getUserMedia({ audio: true })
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
        const r: Recording = { mr, stream, ctx, chunks: [], samples: [], started: Date.now(), secs: 0 }
        rec.current = r
        mr.ondataavailable = (e) => e.data.size && r.chunks.push(e.data)
        mr.onstop = () => stopped(r)
        mr.start(250)
        r.tick = setInterval(() => {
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
        stream?.getTracks().forEach((t) => t.stop())
        toast('The microphone is not available')
        onDone()
      }
    })()
    return () => {
      live = false
      if (rec.current && rec.current.mr.state !== 'inactive') {
        rec.current.keep = false
        rec.current.mr.stop()
      }
    }
  }, [])
  // stopped lets go of the microphone; what was recorded is sent, if asked.
  const stopped = (r: Recording) => {
    clearInterval(r.tick)
    r.stream.getTracks().forEach((t) => t.stop())
    void r.ctx.close()
    r.secs = Math.max(1, Math.round((Date.now() - r.started) / 1000))
    if (r.keep) return void put(r)
    if (r.keep === false) return
    setState('stopped')
    toast('The recording stopped')
  }
  // put seals the recording into the chat and sends it.
  const put = async (r: Recording) => {
    const mime = (r.mr.mimeType || 'audio/webm').split(';')[0]
    try {
      const bytes = new Uint8Array(await new Blob(r.chunks, { type: mime }).arrayBuffer())
      const { id, key } = await call('sealFile', { room, bytes, csrf: csrfToken() })
      if (!r.keep) return
      void send(room, '', { voice: { id, key, mime, dur: r.secs, wave: waveOf(r.samples) } }, undefined, thread)
      onDone()
    } catch (e) {
      if (!r.keep) return
      toast(e instanceof Error ? e.message : 'The voice message was not sent')
      setState('stopped')
    }
  }
  const stop = (keep: boolean) => {
    const r = rec.current
    if (r) r.keep = keep
    if (r && r.mr.state !== 'inactive') r.mr.stop()
    else if (r && keep) void put(r)
    if (r && keep) setState('sending')
    else onDone()
  }
  return (
    <div className="talk-recorder" role="group" aria-label="Recording">
      <IconButton icon="trash" label="Cancel recording" onClick={() => stop(false)} />
      {state === 'recording' && <span className="talk-rec-dot" aria-hidden />}
      <span className="talk-voice-time" role="timer">{clock(seconds)}</span>
      <span className="talk-rec-level" aria-hidden><span style={{ transform: `scaleX(${state === 'recording' ? Math.min(1, level * 2) : 0})` }} /></span>
      <IconButton icon="send" label="Send voice message" className="icon-btn talk-send" disabled={state === 'sending'} onClick={() => stop(true)} />
    </div>
  )
}

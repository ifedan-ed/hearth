// A voice message in the chat: its waveform drawn from the message (the
// loudness the sender's device measured), fetched and opened on the
// device at the first play, then played with its progress across the
// waveform and a speed of 1x, 1.5x or 2x. Its own chunk, loaded by the
// first voice message shown.
//
// Voice messages back to back play one after another, as WhatsApp plays
// them (and the apps, the core's listening.rs): when one ends, the next
// message below it plays if it is a voice message too, after a short
// tone; never past a message of another kind. Each is marked played (on
// this browser) as it starts, and scrolled into view. Pausing, or playing
// another, ends the run there. Others' messages not yet played show a dot.
import { useEffect, useMemo, useRef, useState } from 'react'
import { IconButton } from '../../../ui/ui'
import { openSealed } from './Rich'
import type { Voice } from './types'

const SPEEDS = [1, 1.5, 2]

// Played marks, kept in this browser: "room/attachment" (a voice
// message's attachment id is its own within its room). Refused storage
// means none.
const PLAYED = 'hearth-talk-voice-played'
function readPlayed(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(PLAYED) || '[]')
    return Array.isArray(v) ? v : []
  } catch {
    return []
  }
}
function markPlayed(id: string) {
  const all = readPlayed().filter((x) => x !== id)
  try {
    localStorage.setItem(PLAYED, JSON.stringify([...all, id].slice(-2000)))
  } catch {
    // Storage refused: nothing remembered.
  }
}

// The one voice message playing in the page: another one started pauses
// it (a run goes on only from a note that ends by itself).
let current: HTMLAudioElement | null = null

// nextVoice is the play button of the voice message right below row,
// day lines passed over; none when the next message is of another kind.
export function nextVoice(row: Element | null): HTMLButtonElement | null {
  let n = row?.nextElementSibling ?? null
  while (n && !n.classList.contains('talk-msg')) n = n.nextElementSibling
  return n?.querySelector<HTMLButtonElement>('.talk-voice > button') ?? null
}

// tone is WhatsApp's short blip between two notes of a run.
async function tone() {
  try {
    const ctx = new AudioContext()
    const o = ctx.createOscillator()
    const g = ctx.createGain()
    o.frequency.value = 880
    g.gain.setValueAtTime(0.15, ctx.currentTime)
    g.gain.exponentialRampToValueAtTime(0.001, ctx.currentTime + 0.12)
    o.connect(g).connect(ctx.destination)
    o.start()
    o.stop(ctx.currentTime + 0.12)
    await new Promise((r) => setTimeout(r, 200))
    void ctx.close()
  } catch {
    // No audio context: the next note plays without the tone.
  }
}

// levels reads the waveform's 48 steps (0 to 255, base64); none for a
// message without one.
export function levels(wave: string): number[] {
  try {
    return Array.from(atob(wave), (c) => c.charCodeAt(0) / 255)
  } catch {
    return []
  }
}

// clock is a length as m:ss.
export const clock = (s: number) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, '0')}`

export default function VoicePlayer({ room, v }: { room: number; v: Voice }) {
  const audio = useRef<HTMLAudioElement | null>(null)
  const box = useRef<HTMLSpanElement>(null)
  const key = `${room}/${v.id}`
  const [played, setPlayed] = useState(() => readPlayed().includes(key))
  // One's own message counts as played.
  const [mine, setMine] = useState(false)
  useEffect(() => setMine(!!box.current?.closest('.talk-msg.mine')), [])
  const [playing, setPlaying] = useState(false)
  const [at, setAt] = useState(0)
  const [speed, setSpeed] = useState(0)
  const [failed, setFailed] = useState(false)
  const bars = useMemo(() => levels(v.wave), [v.wave])
  // loading: its file is on the way; a press meanwhile is not another.
  // live: it is still on the page.
  const loading = useRef(false)
  const live = useRef(true)
  useEffect(() => {
    live.current = true
    return () => {
      live.current = false
      audio.current?.pause()
    }
  }, [])
  const toggle = async () => {
    if (loading.current) return
    loading.current = true
    setFailed(false)
    try {
      if (!audio.current) {
        // The element is made and loaded within the tap itself, before
        // the wait for the sealed file: iPhone Safari lets a page play
        // sound only from an element a tap has touched, and the tap may
        // no longer count once the file has been fetched and opened.
        const a = new Audio()
        a.load()
        // Loading a source sets the speed to the default one.
        a.defaultPlaybackRate = a.playbackRate = SPEEDS[speed]
        a.ontimeupdate = () => setAt(a.currentTime)
        a.onended = () => {
          setPlaying(false)
          setAt(0)
          // The run: the next voice message plays on, after the tone.
          const next = nextVoice(box.current?.closest('.talk-msg') ?? null)
          if (next) void tone().then(() => (next.scrollIntoView({ block: 'nearest', behavior: 'smooth' }), next.click()))
        }
        a.onpause = () => setPlaying(false)
        a.onplay = () => {
          if (current && current !== a) current.pause()
          current = a
          setPlaying(true)
          markPlayed(key)
          setPlayed(true)
        }
        audio.current = a
        a.src = await openSealed(room, v)
        if (!live.current) return
      }
      if (audio.current.paused) await audio.current.play()
      else audio.current.pause()
    } catch {
      audio.current = null
      setFailed(true)
    } finally {
      loading.current = false
    }
  }
  const nextSpeed = () => {
    const n = (speed + 1) % SPEEDS.length
    setSpeed(n)
    if (audio.current) audio.current.defaultPlaybackRate = audio.current.playbackRate = SPEEDS[n]
  }
  const done = v.dur > 0 ? at / v.dur : 0
  return (
    <span ref={box} className="talk-voice" role="group" aria-label="Voice message">
      <IconButton icon={playing ? 'pause' : 'play'} label={playing ? 'Pause' : 'Play'} onClick={() => void toggle()} />
      <span className="talk-wave" aria-hidden>
        {bars.map((b, i) => <span key={i} className={i / bars.length < done ? 'on' : ''} style={{ height: `${Math.max(12, Math.round(b * 100))}%` }} />)}
      </span>
      <span className="talk-voice-time">{failed ? 'Not available' : clock(playing || at ? at : v.dur)}</span>
      {!played && !mine && <span className="talk-voice-unplayed" role="img" aria-label="Not played" />}
      <button type="button" className="talk-voice-speed" aria-label="Playback speed" onClick={nextSpeed}>{`${SPEEDS[speed]}×`}</button>
    </span>
  )
}

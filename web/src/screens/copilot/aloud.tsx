// Read an answer aloud in the person's Copilot voice (Settings, Copilot;
// POST /copilot/speech, internal/reader underneath): the Read aloud
// button under an answer and its player, loaded lazily with the first
// finished answer (Thread.tsx), so the chat's first-use code does not
// carry them.
//
// The answer's Markdown is made speakable (no code, no source numbers,
// no marks), cut into pieces at sentence ends under the server's 2000
// characters, and the pieces are fetched one ahead of the one playing,
// so there is no wait between them. One answer reads at a time: starting
// another stops the first, and its button hears so through onEnd.
import { useState } from 'react'
import { IconButton, toast } from '../../ui/ui'
import { audio } from '../reader/api'

/** ReadAloud is the button under an answer: it reads the answer and
 * stops when pressed again, or when it leaves the page (the chat was
 * left). */
export default function ReadAloud({ text }: { text: string }) {
  const [on, setOn] = useState(false)
  return <IconButton icon={on ? 'stop' : 'speak'} label={on ? 'Stop reading' : 'Read aloud'} onClick={(e) => toggle(text, setOn, e.currentTarget)} />
}

// PIECE is the longest piece asked for at once: short enough that the
// first words come quickly, long enough to keep the requests few.
const PIECE = 600

type Player = { stop: () => void; text: string }

let current: Player | null = null

/** toggle reads text aloud, or stops it when it is what is reading; on
 * hears whether it reads (a failure is said in a toast). Reading stops
 * when button leaves the page (the chat was left or closed). */
export function toggle(text: string, on: (reading: boolean) => void, button: Element) {
  if (current?.text === text) return stop()
  on(true)
  const watch = setInterval(() => { if (!button.isConnected) stop(text) }, 1000)
  read(text, () => {}, (err) => {
    clearInterval(watch)
    on(false)
    if (err) toast(err instanceof Error ? err.message : 'Read aloud failed')
  })
}

/** stop ends the reading of text, or whatever reads when none is named. */
export function stop(text?: string) {
  if (current && (text === undefined || current.text === text)) current.stop()
}

/** speakable is an answer's Markdown as text to read: no code blocks, no
 * citation numbers, links as their words, no emphasis or heading marks. */
export function speakable(md: string): string {
  return md
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/`([^`]*)`/g, '$1')
    .replace(/!\[[^\]]*\]\([^)]*\)/g, ' ')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/\[\d+(?:,\s*\d+)*\]/g, '')
    .replace(/^\s{0,3}(?:#{1,6}\s+|>\s?|[-*+]\s+|\d+[.)]\s+)/gm, '')
    .replace(/[*_~]{1,3}([^*_~]+)[*_~]{1,3}/g, '$1')
    .replace(/\|/g, ' ')
    .replace(/[ \t]+/g, ' ')
    .trim()
}

/** pieces cuts text at sentence ends (or, for a sentence too long, at
 * spaces) into pieces of at most PIECE characters. */
export function pieces(text: string): string[] {
  const out: string[] = []
  let cur = ''
  const sentences = text.match(/[^.!?\n]+[.!?]*[\n\s]*|[\n\s]+/g) ?? []
  const push = () => {
    if (cur.trim()) out.push(cur.trim())
    cur = ''
  }
  for (const s of sentences) {
    if (cur.length + s.length <= PIECE) {
      cur += s
      continue
    }
    push()
    let rest = s
    while (rest.length > PIECE) {
      const at = rest.lastIndexOf(' ', PIECE)
      const cut = at > PIECE / 2 ? at : PIECE
      out.push(rest.slice(0, cut).trim())
      rest = rest.slice(cut)
    }
    cur = rest
  }
  push()
  return out
}

/**
 * read reads md aloud, stopping whatever was reading. onPlaying is
 * called when the first piece starts, onEnd when it ends, is stopped or
 * fails (with the error). The returned stop ends it.
 */
export function read(md: string, onPlaying: () => void, onEnd: (err?: unknown) => void): () => void {
  current?.stop()
  const queue = pieces(speakable(md))
  const abort = new AbortController()
  const el = new Audio()
  const fetched = new Map<number, Promise<string>>()
  let done = false
  const get = (i: number) => {
    let p = fetched.get(i)
    if (!p && i < queue.length) {
      p = audio('/api/v1/copilot/speech', { text: queue[i] }, abort.signal).then((b) => URL.createObjectURL(b))
      p.catch(() => {})
      fetched.set(i, p)
    }
    return p
  }
  const finish = (err?: unknown) => {
    if (done) return
    done = true
    abort.abort()
    el.onended = null
    el.pause()
    for (const p of fetched.values()) void p.then((u) => URL.revokeObjectURL(u), () => {})
    if (current === player) current = null
    onEnd(err)
  }
  const play = async (i: number) => {
    const p = get(i)
    if (!p) return finish()
    try {
      const url = await p
      if (done) return
      void get(i + 1)
      el.src = url
      el.onended = () => void play(i + 1)
      await el.play()
      if (i === 0) onPlaying()
    } catch (e) {
      if (!done) finish(e)
    }
  }
  const player: Player = { stop: () => finish(), text: md }
  current = player
  void play(0)
  return player.stop
}

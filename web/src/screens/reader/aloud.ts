// Read aloud: the pieces a view hands over (view.ts ReadSource), spoken
// one after another through Hearth's server and LiteLLM (internal/reader).
// The next two are fetched while one plays, so there is no wait between
// sentences; the one being read is shown on the page (text.ts
// showSpeaking). Nothing is kept: each piece's audio is let go when read.
// jump starts from another sentence (a tap, Read from here) without
// leaving the player: a sentence already fetched plays at once.
//
// It goes on with the screen locked or the app in the background: one
// audio element plays every piece (a phone lets the element that is
// playing go on), the next pieces are fetched ahead, and the system's
// player (the lock screen, headphones, the control centre) shows the
// book and controls it through the Media Session, as a podcast app's
// does. A PDF's pages are read for their words alone meanwhile
// (Pdf.tsx, textOnly), since nothing is drawn while the screen is off.
import { useEffect, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { speak } from './api'
import { showSpeaking } from './text'
import { speaking, whenAnotherSpeaks } from './voice'
import type { ReadSource, Segment } from './view'

export type AloudState = 'idle' | 'loading' | 'playing' | 'paused'

// AHEAD is how many pieces are fetched before they are needed.
const AHEAD = 2

// Playing is what the system's player shows: the book's title and author,
// and its cover.
export type Playing = { title: string; artist?: string; cover?: string }

export function useAloud(speed: number, scroller: () => HTMLElement | null, playing?: Playing) {
  const [state, setState] = useState<AloudState>('idle')
  const [error, setError] = useState<unknown>(null)
  const audio = useRef<HTMLAudioElement | null>(null)
  const run = useRef<{
    source: ReadSource
    queue: Segment[]
    at: number
    audio: Map<number, Promise<string>>
    abort: AbortController
    ended: boolean
    // failed is why the view could hand over no more, if it could not.
    failed: unknown
    // waiting: the piece at is not playing yet (its audio is fetched).
    waiting: boolean
    // asking is the ask for more pieces under way, if any.
    asking: Promise<void> | null
    // turn counts the plays started; a play that waited on its audio
    // goes on only if no later one began meanwhile (a quick skip or tap).
    turn: number
  } | null>(null)
  const speedRef = useRef(speed)
  speedRef.current = speed

  useEffect(() => {
    if (audio.current) audio.current.playbackRate = speed
  }, [speed])

  // One voice at a time (voice.ts): an audiobook is put away as reading
  // starts or resumes, and reading pauses when a book plays. Before the
  // system's player below is set: an audiobook put away clears it.
  const voiced = state === 'playing' || state === 'loading'
  const voicedNow = useRef(voiced)
  voicedNow.current = voiced
  useEffect(() => {
    if (voiced) speaking('aloud')
  }, [voiced])
  useEffect(() => whenAnotherSpeaks('aloud', () => { if (voicedNow.current) controls.current.pause() }), [])

  // The system's player: what is read, its state, and its buttons (play,
  // pause, the previous and next sentence, stop), set while reading.
  const controls = useRef({ pause: () => {}, resume: () => {}, skip: (_by: number) => {}, stop: () => {} })
  useEffect(() => {
    const ms = 'mediaSession' in navigator ? navigator.mediaSession : null
    if (!ms || state === 'idle') return
    if (playing && typeof MediaMetadata === 'function') {
      ms.metadata = new MediaMetadata({ title: playing.title, artist: playing.artist ?? '', artwork: playing.cover ? [{ src: playing.cover }] : [] })
    }
    const handlers: [MediaSessionAction, MediaSessionActionHandler][] = [
      ['play', () => controls.current.resume()],
      ['pause', () => controls.current.pause()],
      ['previoustrack', () => controls.current.skip(-1)],
      ['nexttrack', () => controls.current.skip(1)],
      ['stop', () => controls.current.stop()],
    ]
    for (const [a, h] of handlers) {
      try { ms.setActionHandler(a, h) } catch { /* an action this browser lacks */ }
    }
    return () => {
      for (const [a] of handlers) {
        try { ms.setActionHandler(a, null) } catch { /* as above */ }
      }
    }
  }, [state === 'idle', playing?.title, playing?.artist, playing?.cover])
  useEffect(() => {
    if ('mediaSession' in navigator) navigator.mediaSession.playbackState = state === 'playing' || state === 'loading' ? 'playing' : state === 'paused' ? 'paused' : 'none'
  }, [state])

  // fetchPiece starts fetching piece i's audio (once).
  const fetchPiece = (i: number): Promise<string> | undefined => {
    const r = run.current
    if (!r || i >= r.queue.length) return undefined
    let p = r.audio.get(i)
    if (!p) {
      p = speak(r.queue[i].text, r.abort.signal).then((b) => URL.createObjectURL(b))
      p.catch(() => {})
      r.audio.set(i, p)
    }
    return p
  }

  // more asks the view for the next chapter or page when the queue is
  // nearly done: one ask at a time (a source steps on with each), which
  // a second caller waits for.
  const more = (): Promise<void> => {
    const r = run.current
    if (!r || r.ended) return Promise.resolve()
    r.asking ??= r.source.next().then((next) => {
      r.asking = null
      if (next === null) r.ended = true
      else r.queue.push(...next)
    }, (e: unknown) => {
      r.asking = null
      r.ended = true
      r.failed = e
    })
    return r.asking
  }

  const play = async (i: number) => {
    const r = run.current
    if (!r) return
    const turn = ++r.turn
    const live = () => run.current === r && r.turn === turn
    r.at = i
    r.waiting = true
    // Out of pieces: fetch more until there are some, or the end.
    while (i >= r.queue.length && !r.ended) await more()
    if (!live()) return
    if (i >= r.queue.length) {
      if (r.failed) setError(r.failed)
      else if (!r.queue.length) setError(new ApiError(404, 'no_text', 'There is no text to read here'))
      return stop()
    }
    setState('loading')
    const seg = r.queue[i]
    void fetchPiece(i)
    await seg.show()
    if (!live()) return
    const ranges = seg.ranges()
    showSpeaking(ranges)
    // Keep the piece on screen.
    const sc = scroller()
    if (ranges.length && sc) {
      const box = ranges[0].getBoundingClientRect()
      const view = sc.getBoundingClientRect()
      if (sc.dataset.flow === 'pages') {
        // A book in pages: the page the piece begins on.
        if (box.left < view.left || box.left >= view.right) sc.scrollLeft = Math.floor((box.left - view.left + sc.scrollLeft + 1) / sc.clientWidth) * sc.clientWidth
      } else if (box.top < view.top + 40 || box.bottom > view.bottom - 80) sc.scrollTop += box.top - view.top - view.height / 3
    }
    let url: string
    try {
      url = await fetchPiece(i)!
    } catch (e) {
      if (live()) {
        setError(e)
        stop()
      }
      return
    }
    if (!live()) return
    for (let k = 1; k <= AHEAD; k++) void fetchPiece(i + k)
    if (r.queue.length - i < 4) void more()
    const a = audio.current ?? (audio.current = new Audio())
    a.src = url
    a.playbackRate = speedRef.current
    a.preservesPitch = true
    a.onended = () => {
      URL.revokeObjectURL(url)
      r.audio.delete(i)
      if (live()) void play(i + 1)
    }
    try {
      await a.play()
      if (!live()) return
      r.waiting = false
      setState('playing')
    } catch (e) {
      if (live()) {
        setError(e)
        stop()
      }
    }
  }

  // start reads from where the view is.
  const start = (source: ReadSource) => {
    halt()
    setError(null)
    run.current = { source, queue: [], at: 0, audio: new Map(), abort: new AbortController(), ended: false, failed: null, waiting: false, asking: null, turn: 0 }
    void play(0)
  }

  // jump reads from source's first sentence instead: within what is
  // being read when that sentence is in it (its audio fetched ahead is
  // kept), else as a new start, with the player staying up meanwhile.
  const jump = async (source: ReadSource) => {
    const first = await source.next()
    if (!first?.length) return
    const r = run.current
    const i = r ? r.queue.findIndex((s) => s.key === first[0].key) : -1
    if (r && i >= 0) {
      audio.current?.pause()
      void play(i)
      return
    }
    let given = false
    start({ next: () => (given ? source.next() : ((given = true), Promise.resolve(first))) })
  }

  const pause = () => {
    // Audio still on its way must not start when it comes.
    if (run.current?.waiting) run.current.turn++
    audio.current?.pause()
    setState('paused')
  }
  const resume = () => {
    const r = run.current
    if (r?.waiting) return void play(r.at)
    void audio.current?.play().then(() => setState('playing'))
  }
  const skip = (by: number) => {
    const r = run.current
    if (!r) return
    audio.current?.pause()
    void play(Math.max(0, r.at + by))
  }

  // halt ends the run and its fetches, the player's state left as it is
  // (start replaces it at once).
  const halt = () => {
    const r = run.current
    run.current = null
    if (r) {
      r.abort.abort()
      for (const p of r.audio.values()) void p.then((u) => URL.revokeObjectURL(u), () => {})
    }
    if (audio.current) {
      audio.current.onended = null
      audio.current.pause()
      audio.current.removeAttribute('src')
    }
  }

  const stop = () => {
    halt()
    showSpeaking([])
    setState('idle')
  }

  // Leaving the screen stops reading.
  useEffect(() => () => stop(), [])

  controls.current = { pause, resume, skip, stop }

  return { state, error, start, jump, pause, resume, stop, skip }
}

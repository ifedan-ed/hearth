// The audiobook player: one audio element for the whole of Hearth, kept
// here rather than in a screen, so a book goes on playing as the person
// moves between the Library, a book they read and any other app, with
// the small player (Mini.tsx) on every screen. This module, and with it
// every line of audiobook code, loads when an audiobook is first opened;
// the first page has none of it.
//
// A book is one stretch of time over its files (timeline.ts). The
// element plays one file at a time by its own address
// (/reader/<id>/audio/<n>), which the server answers in ranges, so
// seeking fetches only what it needs; at a file's end the next one
// starts. Speed is the element's own playbackRate with the pitch kept.
//
// The place is the person's, on the server (the reader's own progress
// row: {t, speed}). It is saved every ten seconds while playing, on
// pause, after a seek, and when the page is hidden or goes away; a
// player that is paused never saves, so a device left paused cannot
// overwrite where another went on to. Before a paused player plays again
// (and when its tab is shown again) it asks the server where the book
// is, and goes there if another device moved it.
//
// The system's player (keyboard media keys, headphones, a phone
// browser's lock screen) shows the book, its author, cover and chapter
// and drives play, pause, the two skips, the chapters and seeking,
// through the Media Session.
import { csrfToken } from '../../../api/client'
import type { Opened } from '../api'
import { speaking, whenAnotherSpeaks } from '../voice'
import { BACK, chapterAt, chapterEnd, clampTime, FORWARD, percentOf, previousStart, trackAt, type Chapter, type Track } from './timeline'

export type Book = {
  id: number
  title: string
  author: string
  narrator: string
  // cover is the cover's address, or '' when the book has none.
  cover: string
  duration: number
  version: string
  // path is the file's or folder's place in Files (Show in Files).
  path: string
  tracks: Track[]
  chapters: Chapter[]
}

// The sleep timer: off, at a time (until, in the clock's milliseconds),
// or at the end of the chapter playing.
export type Sleep = { kind: 'off' } | { kind: 'time'; minutes: number; until: number } | { kind: 'chapter'; chapter: number }

export type State = {
  book: Book | null
  // playing: the person wants it to play (it may be fetching audio:
  // waiting).
  playing: boolean
  waiting: boolean
  // time is seconds from the book's start.
  time: number
  chapter: number
  speed: number
  volume: number
  muted: boolean
  sleep: Sleep
  // error is what stopped the audio, in words, or ''.
  error: string
}

// How often the place is saved while playing, and how long after a seek
// or a speed change.
const SAVE_EVERY = 10_000
const SAVE_AFTER = 800
// A place on the server nearer than this to the player's own is the
// same place (the player's own save, a moment old).
const SAME_PLACE = 3
// How often a playing element's clock is looked at for a stall.
const STALL_CHECK = 3000

const VOLUME_KEY = 'hearth-audiobook-volume'

const idle: State = { book: null, playing: false, waiting: false, time: 0, chapter: 0, speed: 1, volume: 1, muted: false, sleep: { kind: 'off' }, error: '' }

// bookOf makes the player's book from an opened audiobook.
export function bookOf(o: Opened): Book {
  const a = o.audio!
  return {
    id: o.file.id, title: o.title, author: o.author ?? '', narrator: a.narrator ?? '', duration: a.duration, version: a.version, path: o.file.path,
    cover: a.cover ? coverUrl(o.file.id, a.version) : '',
    tracks: a.tracks ?? [], chapters: a.chapters ?? [],
  }
}

// coverUrl is where a book's cover is fetched, by its version so the
// browser may keep it.
export const coverUrl = (id: number, version: string) => `/api/v1/reader/${id}/cover?v=${encodeURIComponent(version)}`

class Player {
  private s: State = idle
  private readonly listeners = new Set<() => void>()
  private el: HTMLAudioElement | null = null
  // The track loaded in the element, and a place in it to go to once the
  // element knows the file (a seek asked before its metadata came).
  private track = -1
  private pending: number | null = null
  // known is the server's time of the place as this player last saw it
  // (its own last save, or what it opened with); saved is the place last
  // sent, and savedAt when.
  private known = 0
  private saved = -1
  private savedAt = 0
  private saveTimer = 0
  private sleepTimer = 0
  // The stall watch (unstick): its timer and the element's clock when it
  // last looked.
  private stallTimer = 0
  private stallAt = -1
  // pausedAt is when the player was last paused (0: never), for asking
  // the server before playing on.
  private pausedAt = 0
  // switching is true while the element changes files by the player's
  // own doing: the pause a browser reports then is not the system's.
  private switching = false

  get = (): State => this.s
  subscribe = (fn: () => void): (() => void) => {
    this.listeners.add(fn)
    return () => { this.listeners.delete(fn) }
  }

  private set(patch: Partial<State>) {
    this.s = { ...this.s, ...patch }
    for (const l of this.listeners) l()
  }

  // audio makes the one element, with its listeners, on first use.
  private audio(): HTMLAudioElement {
    if (this.el) return this.el
    // In the page, unseen, rather than loose: the browser's own tools and
    // the tests find it (#audiobook-audio).
    const el = document.createElement('audio')
    el.id = 'audiobook-audio'
    el.hidden = true
    document.body.appendChild(el)
    el.preload = 'metadata'
    // Faster and slower without the voice rising or falling (the default
    // where the property exists; named for the engines that prefixed it).
    for (const k of ['preservesPitch', 'webkitPreservesPitch', 'mozPreservesPitch']) {
      if (k in el) (el as unknown as Record<string, boolean>)[k] = true
    }
    let volume = 1
    try { volume = clampTime(Number(localStorage.getItem(VOLUME_KEY) ?? 1), 1) } catch { /* a private window */ }
    el.volume = volume
    this.s = { ...this.s, volume }
    el.addEventListener('loadedmetadata', () => {
      if (this.pending !== null) {
        el.currentTime = this.pending
        this.pending = null
      }
      el.playbackRate = this.s.speed
    })
    el.addEventListener('timeupdate', () => this.tick())
    el.addEventListener('waiting', () => this.set({ waiting: true }))
    el.addEventListener('playing', () => this.set({ waiting: false, error: '' }))
    el.addEventListener('canplay', () => this.set({ waiting: false }))
    el.addEventListener('ended', () => this.trackEnded())
    // The system paused it (a call, another app's audio, the headphones
    // pulled out): the player follows, and keeps the place.
    el.addEventListener('pause', () => {
      if (this.s.playing && !el.ended && this.pending === null && el.readyState > 0 && !this.switching) this.paused()
    })
    el.addEventListener('error', () => {
      const b = this.s.book
      if (!b || !el.src) return
      const t = b.tracks[this.track]
      const cannot = t && el.canPlayType(t.mime) === ''
      // The element asks for nothing more after a failure: Play, or a
      // seek, gives it the file again (load).
      this.track = -1
      this.set({ playing: false, waiting: false, error: cannot ? `This browser cannot play ${kindName(t.name)} audio` : 'This part of the book could not be played' })
    })
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'hidden') this.save(true)
      else if (!this.s.playing) void this.sync()
    })
    window.addEventListener('pagehide', () => this.save(true))
    // Read aloud started (voice.ts): the book is put away, its place
    // saved, and with it the small player, which would stand over read
    // aloud's own controls on a phone.
    whenAnotherSpeaks('audiobook', () => this.close())
    this.el = el
    return el
  }

  // open takes a book opened in the reader. The same book again (the
  // person came back to its screen) changes nothing; another book takes
  // the player over, the first one's place saved.
  open(o: Opened) {
    if (!o.audio) return
    if (this.s.book?.id === o.file.id) return
    this.close()
    const book = bookOf(o)
    const pos = (o.progress.position ?? {}) as { t?: number; speed?: number }
    const time = clampTime(pos.t ?? 0, book.duration)
    const speed = pos.speed && pos.speed >= 0.5 && pos.speed <= 3 ? pos.speed : 1
    const el = this.audio()
    this.known = stamp(o.progress.updatedAt)
    this.saved = time
    this.pausedAt = 0
    this.set({ ...idle, book, time, speed, chapter: chapterAt(book.chapters, time), volume: el.volume, muted: el.muted })
    this.load(time, false)
    this.session()
  }

  // close stops the book and lets it go, its place saved.
  close() {
    if (!this.s.book) return
    const el = this.audio()
    this.switching = true
    el.pause()
    this.save(true)
    el.removeAttribute('src')
    el.load()
    this.switching = false
    this.track = -1
    this.pending = null
    clearTimeout(this.sleepTimer)
    clearTimeout(this.saveTimer)
    this.set({ ...idle, volume: el.volume, muted: el.muted })
    this.session()
  }

  // load points the element at the track a moment falls in, at that
  // moment, and plays if asked.
  private load(time: number, play: boolean) {
    const b = this.s.book
    if (!b || !b.tracks.length) return
    const el = this.audio()
    const { index, offset } = trackAt(b.tracks, time)
    if (index !== this.track) {
      this.track = index
      this.pending = offset
      this.switching = true
      el.src = `/api/v1/reader/${b.id}/audio/${index}?file=${b.tracks[index].file}&v=${encodeURIComponent(b.version)}`
      el.defaultPlaybackRate = this.s.speed
      el.playbackRate = this.s.speed
      this.switching = false
    } else if (el.readyState > 0 && this.pending === null) {
      el.currentTime = offset
    } else {
      this.pending = offset
    }
    if (play) this.start()
  }

  private start() {
    const el = this.audio()
    speaking('audiobook')
    this.set({ playing: true, error: '' })
    this.sessionState()
    clearInterval(this.stallTimer)
    this.stallAt = -1
    this.stallTimer = window.setInterval(() => this.unstick(), STALL_CHECK)
    el.play().catch((e: unknown) => {
      // A newer load or pause interrupted this play: not a failure.
      if ((e as { name?: string })?.name === 'AbortError') return
      if (this.s.playing) this.set({ playing: false, waiting: false, error: this.s.error || 'Press play to listen' })
      this.sessionState()
    })
  }

  // unstick: WebKit (Safari's engine) can stop after a seek made while
  // playing: the element says it plays, is not seeking and holds the
  // audio ahead, and its clock stands still with no waiting event (seen
  // after a seek on the iPhone lane). Its clock standing still a whole
  // check with the next half second in hand, it is sent a tenth of a
  // second on, which starts it again (sending it to where it already is
  // is ignored, the same moment being no seek).
  private unstick() {
    const el = this.el
    if (!this.s.playing) return clearInterval(this.stallTimer)
    if (!el || el.paused || el.seeking || this.pending !== null || el.readyState < 2 || !held(el, el.currentTime + 0.5)) {
      this.stallAt = -1
      return
    }
    const at = el.currentTime
    if (at === this.stallAt) el.currentTime = at + 0.1
    this.stallAt = at
  }

  play() {
    const b = this.s.book
    if (!b) return
    // At the very end, play starts the book again.
    if (this.s.time >= b.duration - 0.5) this.moveTo(0)
    // Playing must begin inside the press (a phone lets no audio start
    // later), so it starts at once; the server is asked meanwhile where
    // the book is, and the player goes there if another device moved it.
    const idleFor = this.pausedAt ? Date.now() - this.pausedAt : Infinity
    if (this.track < 0) this.load(this.s.time, true)
    else this.start()
    if (idleFor > 5000) void this.sync()
  }

  pause() {
    if (!this.s.book) return
    this.audio().pause()
    this.paused()
  }

  // paused records a pause, whoever made it, and saves the place: the
  // element's own clock at the pause, not the last tick's, and always
  // (a pause a moment after a tick's save, at the same tenth of a second,
  // would otherwise send nothing, and the pause is the moment another
  // device should see as this one's latest).
  private paused() {
    clearInterval(this.stallTimer)
    this.pausedAt = Date.now()
    const t = this.clock()
    this.set({ playing: false, waiting: false, ...(t === null ? {} : { time: t, chapter: chapterAt(this.s.book!.chapters, t) }) })
    this.sessionState()
    this.saved = -1
    this.save(false)
  }

  // clock is the book's time by the element, or null while it has no
  // file or is on its way to a place.
  private clock(): number | null {
    const b = this.s.book
    const el = this.el
    if (!b || !el || this.pending !== null || this.track < 0 || el.readyState === 0) return null
    const tr = b.tracks[this.track]
    return tr ? clampTime(tr.start + el.currentTime, b.duration) : null
  }

  toggle() {
    if (this.s.playing) this.pause()
    else this.play()
  }

  // moveTo puts the book at a moment, without saving.
  private moveTo(t: number) {
    const b = this.s.book
    if (!b) return
    const time = clampTime(t, b.duration)
    const chapter = chapterAt(b.chapters, time)
    // A sleep at the chapter's end follows one to the chapter gone to.
    const sleep = this.s.sleep.kind === 'chapter' ? { ...this.s.sleep, chapter } : this.s.sleep
    this.set({ time, chapter, sleep })
    this.load(time, this.s.playing)
    this.sessionMeta()
    this.sessionPosition()
  }

  // seek goes to a moment of the book and saves it shortly after.
  seek(t: number) {
    this.moveTo(t)
    this.saveSoon()
  }

  skip(by: number) { this.seek(this.s.time + by) }

  toChapter(i: number) {
    const c = this.s.book?.chapters[i]
    if (c) this.seek(c.start)
  }

  nextChapter() {
    const b = this.s.book
    if (b && this.s.chapter + 1 < b.chapters.length) this.seek(b.chapters[this.s.chapter + 1].start)
  }

  previousChapter() {
    const b = this.s.book
    if (b) this.seek(previousStart(b.chapters, this.s.time))
  }

  setSpeed(speed: number) {
    const el = this.audio()
    el.defaultPlaybackRate = speed
    el.playbackRate = speed
    this.set({ speed })
    this.sessionPosition()
    // The speed is kept with the place.
    this.saved = -1
    this.saveSoon()
  }

  setVolume(volume: number) {
    const el = this.audio()
    el.volume = clampTime(volume, 1)
    if (volume > 0) el.muted = false
    try { localStorage.setItem(VOLUME_KEY, String(el.volume)) } catch { /* a private window */ }
    this.set({ volume: el.volume, muted: el.muted })
  }

  setMuted(muted: boolean) {
    this.audio().muted = muted
    this.set({ muted })
  }

  // setSleep sets the sleep timer: a number of minutes, 'chapter' for
  // the end of the chapter playing, or null for off.
  setSleep(to: number | 'chapter' | null) {
    clearTimeout(this.sleepTimer)
    if (to === null) return this.set({ sleep: { kind: 'off' } })
    if (to === 'chapter') return this.set({ sleep: { kind: 'chapter', chapter: this.s.chapter } })
    const until = Date.now() + to * 60_000
    // The timer, and the clock looked at as the audio moves: a browser
    // slows a hidden page's timers, never its audio.
    this.sleepTimer = window.setTimeout(() => this.sleepDue(), to * 60_000)
    this.set({ sleep: { kind: 'time', minutes: to, until } })
  }

  private sleepDue() {
    const sl = this.s.sleep
    if (sl.kind !== 'time' || Date.now() < sl.until) return
    clearTimeout(this.sleepTimer)
    this.set({ sleep: { kind: 'off' } })
    if (this.s.playing) this.pause()
  }

  // tick follows the element's clock: the book's time and chapter, the
  // sleep timer, the regular save.
  private tick() {
    const b = this.s.book
    const time = this.clock()
    if (!b || time === null) return
    const sl = this.s.sleep
    // The end of the chapter the sleep was set in: stop there.
    if (sl.kind === 'chapter' && this.s.playing) {
      const end = chapterEnd(b.chapters, sl.chapter, b.duration)
      if (time >= end && end < b.duration) return this.sleepAt(end)
    }
    const chapter = chapterAt(b.chapters, time)
    const changed = chapter !== this.s.chapter
    this.set({ time, chapter })
    if (changed) this.sessionMeta()
    this.sessionPosition()
    this.sleepDue()
    if (this.s.playing && Date.now() - this.savedAt > SAVE_EVERY) this.save(false)
  }

  // sleepAt stops at a chapter's end, the next chapter ready to play.
  private sleepAt(end: number) {
    this.audio().pause()
    this.set({ sleep: { kind: 'off' } })
    this.paused()
    this.moveTo(end)
    this.save(false)
  }

  // trackEnded goes on with the next file, or stops at the book's end.
  private trackEnded() {
    const b = this.s.book
    if (!b) return
    const next = this.track + 1
    if (next >= b.tracks.length) {
      this.pausedAt = Date.now()
      this.set({ playing: false, waiting: false, time: b.duration, chapter: Math.max(0, b.chapters.length - 1), sleep: { kind: 'off' } })
      this.sessionState()
      this.save(false)
      return
    }
    const at = b.tracks[next].start
    if (this.s.sleep.kind === 'chapter' && chapterEnd(b.chapters, this.s.sleep.chapter, b.duration) <= at + 0.001) return this.sleepAt(at)
    this.set({ time: at, chapter: chapterAt(b.chapters, at) })
    this.load(at, this.s.playing)
    this.sessionMeta()
  }

  // save sends the place when it moved since it was last sent. leaving:
  // the page may be going away, so the request must outlive it.
  private save(leaving: boolean) {
    clearTimeout(this.saveTimer)
    const b = this.s.book
    if (!b) return
    const t = Math.round(this.s.time * 10) / 10
    if (t === this.saved) return
    this.saved = t
    this.savedAt = Date.now()
    fetch(`/api/v1/reader/${b.id}/progress`, {
      method: 'PUT', credentials: 'same-origin', keepalive: leaving,
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfToken() },
      body: JSON.stringify({ position: { t, speed: this.s.speed }, percent: percentOf(t, b.duration) }),
    }).then((r) => (r.ok ? r.json() : null)).then((p: { updatedAt?: string } | null) => {
      // Later saves' stamps are later: the newest one stands.
      if (this.s.book?.id === b.id) this.known = Math.max(this.known, stamp(p?.updatedAt))
    }, () => window.setTimeout(() => void this.again(b, t), SAVE_EVERY))
  }

  // again sends a place whose save was lost, unless a later one went out
  // or another device moved the book meanwhile. (Left for the page's
  // leaving, it would be the newest place, however old.)
  private async again(b: Book, t: number) {
    if (this.s.book?.id !== b.id || this.saved !== t) return
    this.saved = -1
    if (!this.s.playing) await this.sync()
    this.save(false)
  }

  private saveSoon() {
    clearTimeout(this.saveTimer)
    this.saveTimer = window.setTimeout(() => this.save(false), SAVE_AFTER)
  }

  // sync asks the server where the book is, and goes there when another
  // device moved it since this player last saved or looked.
  private async sync() {
    const b = this.s.book
    if (!b) return
    try {
      const r = await fetch(`/api/v1/reader/${b.id}/progress`, { credentials: 'same-origin' })
      if (!r.ok) return
      const p = (await r.json()) as { position?: { t?: number; speed?: number }; updatedAt?: string }
      if (this.s.book?.id !== b.id || stamp(p.updatedAt) <= this.known || typeof p.position?.t !== 'number') return
      this.known = stamp(p.updatedAt)
      const t = clampTime(p.position.t, b.duration)
      if (Math.abs(t - this.s.time) <= SAME_PLACE) return
      if (p.position.speed && p.position.speed !== this.s.speed) {
        const el = this.audio()
        el.defaultPlaybackRate = el.playbackRate = p.position.speed
        this.set({ speed: p.position.speed })
      }
      this.saved = Math.round(t * 10) / 10
      this.moveTo(t)
    } catch { /* offline: it plays on from where it is */ }
  }

  // The system's player.
  private session() {
    const ms = 'mediaSession' in navigator ? navigator.mediaSession : null
    if (!ms) return
    const on = !!this.s.book
    const handlers: [MediaSessionAction, MediaSessionActionHandler][] = [
      ['play', () => this.play()],
      ['pause', () => this.pause()],
      ['stop', () => this.pause()],
      ['seekbackward', (d) => this.skip(-(d.seekOffset || BACK))],
      ['seekforward', (d) => this.skip(d.seekOffset || FORWARD)],
      ['previoustrack', () => this.previousChapter()],
      ['nexttrack', () => this.nextChapter()],
      ['seekto', (d) => { if (typeof d.seekTime === 'number') this.seek(d.seekTime) }],
    ]
    for (const [a, h] of handlers) {
      try { ms.setActionHandler(a, on ? h : null) } catch { /* an action this browser lacks */ }
    }
    if (!on) ms.metadata = null
    this.sessionMeta()
    this.sessionState()
  }

  private sessionMeta() {
    const b = this.s.book
    if (!b || !('mediaSession' in navigator) || typeof MediaMetadata !== 'function') return
    const chapter = b.chapters[this.s.chapter]?.title ?? ''
    // The chapter is the line a lock screen shows largest; the book is
    // its album.
    navigator.mediaSession.metadata = new MediaMetadata({
      title: chapter && chapter !== b.title ? chapter : b.title, artist: b.author, album: b.title,
      artwork: b.cover ? [{ src: b.cover, sizes: '512x512' }] : [],
    })
  }

  private sessionState() {
    if ('mediaSession' in navigator) navigator.mediaSession.playbackState = !this.s.book ? 'none' : this.s.playing ? 'playing' : 'paused'
  }

  private sessionPosition() {
    const b = this.s.book
    if (!b || !('mediaSession' in navigator) || !navigator.mediaSession.setPositionState) return
    try {
      navigator.mediaSession.setPositionState({ duration: b.duration, position: clampTime(this.s.time, b.duration), playbackRate: this.s.speed })
    } catch { /* a state this browser refuses */ }
  }
}

// held says whether the element has the audio at a moment of its file.
function held(el: HTMLAudioElement, t: number): boolean {
  const b = el.buffered
  for (let i = 0; i < b.length; i++) if (b.start(i) <= t && t <= b.end(i)) return true
  return false
}

// stamp reads a server time as a number that orders (0 when there is
// none).
const stamp = (at?: string): number => (at ? Date.parse(at) || 0 : 0)

// kindName names a file's format for the person, by its extension
// ("MP3", "OGG").
function kindName(name: string): string {
  return /\.([a-z0-9]{2,4})$/i.exec(name)?.[1].toUpperCase() ?? 'this'
}

// The one player.
export const player = new Player()

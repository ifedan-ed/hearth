// An audiobook's screen (/reader/<id>, when the file opened is one): the
// cover, title, author and narrator, the chapter playing, a line to seek
// along, play and pause with back 15 s and forward 30 s and the chapters
// either side, then speed, the sleep timer, volume and Bookmark; beside
// it (under it on a phone) the chapters, the one playing marked, and
// one's bookmarks. The sound is the player's (player.ts), which this
// screen only shows and drives: leaving the screen leaves the book
// playing, with the small player (Mini.tsx) in its place.
import { useEffect, useState, useSyncExternalStore } from 'react'
import { api } from '../../../api/client'
import { inApp } from '../../../lib/inApp'
import { navigate } from '../../../lib/router'
import { AppFrame } from '../../../ui/layout'
import { RowMenu } from '../../../ui/rowmenu'
import { Button, Dialog, ErrorText, toast, useAction } from '../../../ui/ui'
import { parent, routeOf } from '../../files/paths'
import { readerApi, type Opened } from '../api'
import { Cover, Glyph, GlyphButton } from './glyphs'
import { showMini } from './mini'
import { bookOf, player, type Book, type State } from './player'
import { BACK, chapterAt, clock, FORWARD, long, percentOf, SLEEPS, SPEEDS } from './timeline'
import '../reader.css'
import '../../../ui/shared.css'
import './audio.css'

// A bookmark in an audiobook: a moment, with a note.
type AudioBookmark = { id: number; position: { t: number }; percent: number; label: string; created: string }

export default function Audiobook({ opened, back }: { opened: Opened; back: () => void }) {
  const live = useSyncExternalStore(player.subscribe, player.get)
  useEffect(() => {
    player.open(opened)
    showMini()
  }, [opened])
  // Until the player has the book (the effect above), the screen shows
  // it as opened: the same picture, not yet playing.
  const mine = live.book?.id === opened.file.id
  const book: Book = mine ? live.book! : bookOf(opened)
  const s: State = mine ? live : { ...live, book, playing: false, waiting: false, error: '', sleep: { kind: 'off' }, time: placeOf(opened), chapter: chapterAt(book.chapters, placeOf(opened)) }
  const [list, setList] = useState<'chapters' | 'bookmarks'>('chapters')
  const [bookmarks, setBookmarks] = useState<AudioBookmark[]>(() => ((opened.bookmarks ?? []) as unknown as AudioBookmark[]).filter((b) => typeof b.position?.t === 'number'))
  // The moment a bookmark is being made at (the dialog is open).
  const [marking, setMarking] = useState<number | null>(null)
  const [more, setMore] = useState<{ x: number; y: number } | null>(null)
  const hours = book.duration >= 3600
  const chapter = book.chapters[s.chapter]

  // Space plays and pauses, the arrows skip, as a player's keys do,
  // unless a field or a button has the keys.
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null
      if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || (t && /^(INPUT|SELECT|TEXTAREA|BUTTON|A)$/.test(t.tagName)) || document.querySelector('dialog[open]')) return
      if (e.key === ' ') player.toggle()
      else if (e.key === 'ArrowLeft') player.skip(-BACK)
      else if (e.key === 'ArrowRight') player.skip(FORWARD)
      else return
      e.preventDefault()
    }
    addEventListener('keydown', key)
    return () => removeEventListener('keydown', key)
  }, [])
  useEffect(() => {
    document.title = `${book.title} - Hearth Suite`
  }, [book.title])

  const removeBookmark = (b: AudioBookmark) => {
    void readerApi.deleteBookmark(book.id, b.id).then(() => setBookmarks((bs) => bs.filter((x) => x.id !== b.id)), (e) => toast(e instanceof Error ? e.message : 'Not removed'))
  }

  return (
    <AppFrame className="reader audiobook">
      <div className="reader-content ab">
        <div className="reader-bar">
          {!inApp && <GlyphButton glyph="back" label="Back" onClick={back} />}
          <div className="reader-title">
            <span className="reader-name" title={book.title}>{book.title}</span>
            <span className="reader-where">{chapter ? chapter.title + ' · ' : ''}{Math.round(percentOf(s.time, book.duration))}%</span>
          </div>
          <div className="reader-actions">
            <GlyphButton glyph="more" label="More" aria-haspopup="menu" aria-expanded={!!more}
              onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMore(more ? null : { x: r.right, y: r.bottom + 4 }) }} />
          </div>
        </div>
        {more && <RowMenu at={more} close={() => setMore(null)} actions={[
          { label: 'Library', icon: 'book', run: () => navigate('/files/library') },
          { label: 'Show in Files', icon: 'folder', run: () => navigate(routeOf(opened.file.isDir ? book.path : parent(book.path))) },
        ]} />}
        <div className="ab-body">
          <section className="ab-now" aria-label="Now playing">
            <Cover book={book} />
            <h1 className="ab-title">{book.title}</h1>
            {book.author && <p className="ab-by">{book.author}</p>}
            <p className="ab-by muted">{book.narrator ? `Read by ${book.narrator} · ` : ''}{long(book.duration)}</p>
            <p className="ab-chapter" data-testid="ab-chapter">{chapter?.title ?? ''}</p>
            <div className="ab-seek">
              <input type="range" aria-label="Position" min={0} max={Math.max(1, Math.floor(book.duration))} step={1} value={Math.floor(s.time)}
                aria-valuetext={`${clock(s.time, hours)} of ${clock(book.duration, hours)}`}
                onChange={(e) => player.seek(Number(e.target.value))} />
              <div className="ab-times">
                <span data-testid="ab-elapsed">{clock(s.time, hours)}</span>
                <span>-{clock(book.duration - s.time, hours)}</span>
              </div>
            </div>
            <div className="ab-controls" role="group" aria-label="Playback">
              <GlyphButton glyph="previous" label="Previous chapter" onClick={() => player.previousChapter()} />
              <GlyphButton glyph="back15" label="Back 15 seconds" size={28} onClick={() => player.skip(-BACK)} />
              <GlyphButton glyph={s.playing ? 'pause' : 'play'} label={s.playing ? 'Pause' : 'Play'} size={32} className="ab-play" aria-busy={s.waiting || undefined} onClick={() => player.toggle()} />
              <GlyphButton glyph="forward30" label="Forward 30 seconds" size={28} onClick={() => player.skip(FORWARD)} />
              <GlyphButton glyph="next" label="Next chapter" disabled={s.chapter >= book.chapters.length - 1} onClick={() => player.nextChapter()} />
            </div>
            {s.error && <div className="error-text" role="alert">{s.error}</div>}
            <div className="ab-options">
              <div className="field">
                <label htmlFor="ab-speed">Speed</label>
                <select id="ab-speed" value={s.speed} onChange={(e) => player.setSpeed(Number(e.target.value))}>
                  {(SPEEDS.includes(s.speed) ? SPEEDS : [...SPEEDS, s.speed].sort((a, b) => a - b)).map((v) => <option key={v} value={v}>{v}×</option>)}
                </select>
              </div>
              <div className="field">
                <label htmlFor="ab-sleep">Sleep timer</label>
                <select id="ab-sleep" value={s.sleep.kind === 'time' ? String(s.sleep.minutes) : s.sleep.kind}
                  onChange={(e) => player.setSleep(e.target.value === 'off' ? null : e.target.value === 'chapter' ? 'chapter' : Number(e.target.value))}>
                  <option value="off">Off</option>
                  {SLEEPS.map((m) => <option key={m} value={m}>{m} minutes</option>)}
                  <option value="chapter">End of chapter</option>
                </select>
              </div>
              <SleepLeft s={s} />
              <div className="ab-volume">
                <GlyphButton glyph={s.muted || s.volume === 0 ? 'muted' : 'volume'} label={s.muted ? 'Unmute' : 'Mute'} aria-pressed={s.muted} onClick={() => player.setMuted(!s.muted)} />
                <input type="range" aria-label="Volume" min={0} max={1} step={0.05} value={s.muted ? 0 : s.volume} onChange={(e) => player.setVolume(Number(e.target.value))} />
              </div>
              <Button onClick={() => setMarking(Math.floor(s.time))}><Glyph name="bookmark" size={18} /> Bookmark</Button>
            </div>
          </section>
          <section className="ab-lists" aria-label="Chapters and bookmarks">
            <div className="segmented" role="tablist" aria-label="Show">
              <button role="tab" aria-selected={list === 'chapters'} onClick={() => setList('chapters')}>Chapters</button>
              <button role="tab" aria-selected={list === 'bookmarks'} onClick={() => setList('bookmarks')}>Bookmarks{bookmarks.length ? ` (${bookmarks.length})` : ''}</button>
            </div>
            {list === 'chapters' ? (
              <ol className="ab-list" aria-label="Chapters">
                {book.chapters.map((c, i) => (
                  <li key={i}>
                    <button type="button" aria-current={i === s.chapter ? 'true' : undefined} onClick={() => player.toChapter(i)}>
                      <span className="ab-list-name">{c.title}</span>
                      <span className="ab-list-time">{clock(c.start, hours)}</span>
                    </button>
                  </li>
                ))}
              </ol>
            ) : bookmarks.length === 0 ? <p className="muted ab-none">No bookmarks</p> : (
              <ul className="ab-list" aria-label="Bookmarks">
                {[...bookmarks].sort((a, b) => a.position.t - b.position.t).map((b) => (
                  <li key={b.id} className="ab-mark">
                    <button type="button" onClick={() => player.seek(b.position.t)}>
                      <span className="ab-list-name">{b.label || book.chapters[chapterAt(book.chapters, b.position.t)]?.title}</span>
                      <span className="ab-list-time">{clock(b.position.t, hours)}</span>
                    </button>
                    <GlyphButton glyph="trash" label={`Remove bookmark at ${clock(b.position.t, hours)}`} size={20} onClick={() => removeBookmark(b)} />
                  </li>
                ))}
              </ul>
            )}
          </section>
        </div>
      </div>
      {marking !== null && (
        <BookmarkDialog book={book} at={marking} hours={hours} onClose={() => setMarking(null)}
          onSaved={(b) => { setBookmarks((bs) => [...bs, b]); setMarking(null); setList('bookmarks') }} />
      )}
    </AppFrame>
  )
}

// placeOf is where an opened book was left, in seconds.
function placeOf(o: Opened): number {
  const t = (o.progress.position as { t?: number } | null)?.t
  return typeof t === 'number' ? t : 0
}

// SleepLeft says how long the sleep timer has left, while it runs.
function SleepLeft({ s }: { s: State }) {
  const [, tick] = useState(0)
  const timed = s.sleep.kind === 'time'
  useEffect(() => {
    if (!timed) return
    const t = setInterval(() => tick((n) => n + 1), 1000)
    return () => clearInterval(t)
  }, [timed])
  if (s.sleep.kind !== 'time') return null
  return <span className="ab-sleep-left muted" role="status">{clock(Math.max(0, (s.sleep.until - Date.now()) / 1000))} left</span>
}

// BookmarkDialog keeps a moment of the book, with a note if one is
// typed.
function BookmarkDialog({ book, at, hours, onClose, onSaved }: { book: Book; at: number; hours: boolean; onClose: () => void; onSaved: (b: AudioBookmark) => void }) {
  const [note, setNote] = useState('')
  const save = useAction(async () => {
    onSaved(await api<AudioBookmark>('POST', `/reader/${book.id}/bookmarks`, { position: { t: at }, percent: percentOf(at, book.duration), label: note.trim() }))
  })
  const chapter = book.chapters[chapterAt(book.chapters, at)]?.title
  return (
    <Dialog open title="Bookmark" onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
        <div className="field">
          <span className="field-name">Time</span>
          <span className="field-value">{clock(at, hours)}{chapter ? ` · ${chapter}` : ''} · {long(book.duration - at)} left</span>
        </div>
        <div className="field">
          <label htmlFor="ab-note">Note</label>
          <input id="ab-note" value={note} maxLength={200} autoFocus onChange={(e) => setNote(e.target.value)} />
        </div>
        <ErrorText error={save.error} />
        <div className="actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" kind="primary" busy={save.busy}>Save</Button>
        </div>
      </form>
    </Dialog>
  )
}

// The small player: while a book is loaded in the player and its own
// screen is not the one open, a card at the foot of the window shows the
// cover, the title and chapter, back 15 s, play or pause, forward 30 s
// and close; the cover and title lead back to the book. It stays as the
// person moves around the Reader and the rest of Hearth.
//
// It draws from a root of its own at the end of the body, made the first
// time an audiobook is opened, rather than from the shell: the shell is
// on the first page, whose script is at its ceiling, and this way the
// first page carries nothing for it (docs/performance.md, "Audiobooks").
// It reads the address through the app's router, as any screen does.
import { useEffect, useSyncExternalStore } from 'react'
import { createRoot } from 'react-dom/client'
import { navigate, usePath } from '../../../lib/router'
import { Cover, GlyphButton } from './glyphs'
import { player } from './player'
import { BACK, FORWARD } from './timeline'
import './audio.css'

let shown = false

// showMini mounts the small player, once.
export function showMini() {
  if (shown) return
  shown = true
  const host = document.createElement('div')
  host.id = 'audiobook-mini'
  document.body.appendChild(host)
  createRoot(host).render(<Mini />)
}

function Mini() {
  const s = useSyncExternalStore(player.subscribe, player.get)
  const path = usePath()
  const book = s.book
  const visible = !!book && path !== `/reader/${book.id}`
  // While it shows, the page ends above it (audio.css, ab-mini-on), so
  // the last row of a list can always be scrolled out from under it.
  useEffect(() => {
    document.documentElement.classList.toggle('ab-mini-on', visible)
  }, [visible])
  if (!book || !visible) return null
  const open = () => navigate(`/reader/${book.id}`)
  return (
    <div className="ab-mini" role="region" aria-label="Audiobook" data-surface="card">
      <button type="button" className="ab-mini-open" onClick={open} aria-label={`Open ${book.title}`}>
        <Cover book={book} size={40} />
        <span className="ab-mini-text">
          <span className="ab-mini-title">{book.title}</span>
          <span className="ab-mini-sub">{book.chapters[s.chapter]?.title ?? book.author}</span>
        </span>
      </button>
      <GlyphButton glyph="back15" label="Back 15 seconds" className="ab-mini-skip" onClick={() => player.skip(-BACK)} />
      <GlyphButton glyph={s.playing ? 'pause' : 'play'} label={s.playing ? 'Pause' : 'Play'} aria-busy={s.waiting || undefined} onClick={() => player.toggle()} />
      <GlyphButton glyph="forward30" label="Forward 30 seconds" className="ab-mini-skip" onClick={() => player.skip(FORWARD)} />
      <GlyphButton glyph="close" label="Close the audiobook" onClick={() => player.close()} />
      <span className="ab-mini-bar" aria-hidden><span style={{ width: `${book.duration ? (s.time / book.duration) * 100 : 0}%` }} /></span>
    </div>
  )
}

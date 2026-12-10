// The audiobook player's own icons, drawn here so they load with the
// player and nowhere else (the shared sets, ui/icons.tsx and
// ui/iconsMore.ts, load with the first page and the first app screen).
// Material Design Icons, as the rest of Hearth.
import {
  mdiBookmarkOutline, mdiClose, mdiDotsHorizontal, mdiArrowLeft, mdiFastForward30, mdiFolderOutline, mdiHeadphones, mdiPause, mdiPlay, mdiRewind15,
  mdiSkipNext, mdiSkipPrevious, mdiTrashCanOutline, mdiVolumeHigh, mdiVolumeOff,
} from '@mdi/js'
import { useState, type ButtonHTMLAttributes } from 'react'

const paths = {
  play: mdiPlay, pause: mdiPause, back15: mdiRewind15, forward30: mdiFastForward30, previous: mdiSkipPrevious, next: mdiSkipNext,
  volume: mdiVolumeHigh, muted: mdiVolumeOff, bookmark: mdiBookmarkOutline, close: mdiClose, headphones: mdiHeadphones,
  more: mdiDotsHorizontal, back: mdiArrowLeft, folder: mdiFolderOutline, trash: mdiTrashCanOutline,
}
export type GlyphName = keyof typeof paths

export function Glyph({ name, size = 24 }: { name: GlyphName; size?: number }) {
  return <svg className="icon" width={size} height={size} viewBox="0 0 24 24" fill="currentColor" aria-hidden><path d={paths[name]} /></svg>
}

// GlyphButton is an icon button (ui.tsx's IconButton, with a glyph).
export function GlyphButton({ glyph, label, size, className, ...rest }: ButtonHTMLAttributes<HTMLButtonElement> & { glyph: GlyphName; label: string; size?: number }) {
  return (
    <button type="button" className={`icon-btn${className ? ' ' + className : ''}`} aria-label={label} title={label} {...rest}>
      <Glyph name={glyph} size={size} />
    </button>
  )
}

// Cover is the book's cover, or a pair of headphones when it has none
// (or the picture does not load).
export function Cover({ book, size }: { book: { cover: string }; size?: number }) {
  const [failed, setFailed] = useState(false)
  return (
    <span className="ab-cover" style={size ? { width: size, height: size } : undefined}>
      {book.cover && !failed ? <img src={book.cover} alt="" onError={() => setFailed(true)} /> : <Glyph name="headphones" size={size ? size / 2 : 64} />}
    </span>
  )
}

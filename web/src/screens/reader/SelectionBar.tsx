// SelectionBar floats by selected text, as in Apple Books and Kindle: the
// five colours (a highlight in the style chosen last), the style, a note,
// look up (Lookup.tsx), copy, and read from here when read aloud is on. Nothing stays on after
// it: the bar goes with the selection, there is no highlighting mode.
//
// Where it sits: above the selection with a mouse; below it on a touch
// screen, where the system's own copy and look-up callout takes the space
// above; on the other side when there is no room. On a narrow phone the
// colours and the actions are two rows, so every target keeps 44 px.
import { useLayoutEffect, useRef, useState } from 'react'
import { IconButton } from '../../ui/ui'
import { COLORS, STYLES, type Color, type Style } from './api'

// The styles' names and icons (the bar's style button, the highlight
// dialog's picker).
export const STYLE_LOOK: Record<Style, { label: string; icon: 'highlighter' | 'underline' | 'strike' }> = {
  highlight: { label: 'Highlight', icon: 'highlighter' }, underline: { label: 'Underline', icon: 'underline' }, strike: { label: 'Strike through', icon: 'strike' },
}

type Props = {
  rect: DOMRect
  busy: boolean
  style: Style
  onStyle: (s: Style) => void
  onColor: (c: Color) => void
  onNote: () => void
  onLookup: () => void
  // Look up's code is fetched when its button is pointed at or focused,
  // so the press opens it at once.
  onLookupNear: () => void
  onCopy: () => void
  onRead?: () => void
}

export function SelectionBar({ rect, busy, style, onStyle, onColor, onNote, onLookup, onLookupNear, onCopy, onRead }: Props) {
  const box = useRef<HTMLDivElement>(null)
  const [size, setSize] = useState({ width: 280, height: 48 })
  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    // Measured as drawn: it may grow once its icons are in, or take two
    // rows on a phone; kept inside the window whatever its size.
    const measure = () => setSize({ width: el.offsetWidth, height: el.offsetHeight })
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  const touch = matchMedia('(pointer: coarse)').matches
  const gap = 8
  const above = rect.top - size.height - gap
  const below = rect.bottom + gap
  const roomBelow = below + size.height <= innerHeight - gap
  const top = (touch ? !roomBelow && above >= gap : above >= gap || !roomBelow) ? Math.max(gap, above) : Math.min(below, innerHeight - size.height - gap)
  const left = Math.max(gap, Math.min(rect.left + rect.width / 2 - size.width / 2, document.documentElement.clientWidth - size.width - gap))
  // The next style, for the style button: it goes round the three.
  const next = STYLES[(STYLES.indexOf(style) + 1) % STYLES.length]
  return (
    <div className="reader-selbar" ref={box} role="toolbar" aria-label="Highlight" data-surface="popover" style={{ top, left }} onMouseDown={(e) => e.preventDefault()}>
      <div className="reader-selbar-colors">
        {COLORS.map((c) => (
          <button key={c} className={`reader-dot c-${c} s-${style}`} aria-label={`Highlight ${c}`} title={`Highlight ${c}`} disabled={busy} onClick={() => onColor(c)} />
        ))}
      </div>
      <span className="reader-selbar-sep" aria-hidden="true" />
      <div className="reader-selbar-actions">
        <IconButton icon={STYLE_LOOK[style].icon} label={`Style: ${STYLE_LOOK[style].label}`} onClick={() => onStyle(next)} />
        <IconButton icon="note" label="Note" disabled={busy} onClick={onNote} />
        <IconButton icon="lookup" label="Look up" onClick={onLookup} onPointerEnter={onLookupNear} onFocus={onLookupNear} onPointerDown={onLookupNear} />
        <IconButton icon="copy" label="Copy" onClick={onCopy} />
        {onRead && <IconButton icon="speak" label="Read from here" onClick={onRead} />}
      </div>
    </div>
  )
}

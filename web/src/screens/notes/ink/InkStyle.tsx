// The ink editor's panel: a pen's colours and widths, or what the eraser
// takes. It sits under its button, inside the toolbar's width; a press
// outside the toolbar or Escape closes it.
import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react'
import type { Prefs, Tool } from './InkEditor'

export default function InkStyle({ btn, tool, label, prefs, setPrefs, looks, style, setStyle, dotSize, close }: {
  btn: RefObject<HTMLButtonElement | null>; tool: Tool; label: string
  prefs: Prefs; setPrefs: (p: Partial<Prefs>) => void
  looks: { colours: string[]; names: string[]; widths: number[]; widthNames: string[] }
  style: [number, number]; setStyle: (v: [number, number]) => void
  dotSize: (w: number, tool: Tool) => number; close: () => void
}) {
  const el = useRef<HTMLDivElement>(null)
  const [left, setLeft] = useState(0)
  useLayoutEffect(() => {
    const b = btn.current, p = el.current
    const bar = p?.parentElement
    if (!b || !p || !bar) return
    setLeft(Math.max(0, Math.min(b.offsetLeft, bar.clientWidth - p.offsetWidth)))
  }, [btn, tool])
  const closing = useRef(close)
  closing.current = close
  useEffect(() => {
    const away = (e: PointerEvent) => { if (!el.current?.parentElement?.contains(e.target as Node)) closing.current() }
    addEventListener('pointerdown', away, true)
    return () => removeEventListener('pointerdown', away, true)
  }, [])
  return (
    <div ref={el} className="popover ink-pop" data-surface="popover" role="group" aria-label={label} style={{ left }}>
      {tool === 'eraser' ? (
        <div className="ink-pop-row">
          <button type="button" className={`ink-btn${prefs.whole ? ' on' : ''}`} aria-pressed={prefs.whole} onClick={() => setPrefs({ whole: true })}>Whole strokes</button>
          <button type="button" className={`ink-btn${prefs.whole ? '' : ' on'}`} aria-pressed={!prefs.whole} onClick={() => setPrefs({ whole: false })}>Part</button>
        </div>
      ) : (
        <>
          <div className="ink-pop-row" role="group" aria-label="Colour">
            {looks.colours.map((c, i) => (
              <button key={c} type="button" className={`ink-color${style[0] === i ? ' on' : ''}`} aria-label={looks.names[i]} aria-pressed={style[0] === i} title={looks.names[i]}
                onClick={() => setStyle([i, style[1]])}><span style={{ background: c }} /></button>
            ))}
          </div>
          <div className="ink-pop-row" role="group" aria-label="Width">
            {looks.widths.map((s, i) => (
              <button key={s} type="button" className={`ink-width${style[1] === i ? ' on' : ''}`} aria-label={looks.widthNames[i]} aria-pressed={style[1] === i} title={looks.widthNames[i]}
                onClick={() => setStyle([style[0], i])}><span style={{ width: dotSize(s, tool), height: dotSize(s, tool) }} /></button>
            ))}
          </div>
        </>
      )}
    </div>
  )
}

/** glide carries a finger's scroll on after it lifts (Pen only), slowing
 * down, as a native scroll does, until another gesture begins. */
export function glide(el: Element, v: number, busy: () => boolean) {
  let last = performance.now()
  const step = (now: number) => {
    const dt = now - last
    last = now
    v *= Math.pow(0.95, dt / 16)
    if (Math.abs(v) < 0.02 || busy()) return
    el.scrollBy(0, v * dt)
    requestAnimationFrame(step)
  }
  requestAnimationFrame(step)
}

// The call's React button with its row of emoji, and each reaction over the
// tile of whoever sent it (reactions.ts): put into the tile by a portal, so
// the call's view (LiveView.tsx) carries nothing of it.
import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type KeyboardEvent } from 'react'
import { createPortal } from 'react-dom'
import { useDismiss } from '../../../lib/dismiss'
import { Ctl } from './LiveView'
import * as live from './live'
import * as re from './reactions'
import './reactions.css'

export default function Reactions({ full }: { full: Element | null }) {
  const [open, setOpen] = useState(false)
  const box = useRef<HTMLSpanElement>(null)
  const button = useRef<HTMLElement>(null)
  useSyncExternalStore(live.subscribe, live.getLive)
  const shown = useSyncExternalStore(re.subscribe, re.getShown)
  useEffect(re.hear, [])
  // A person's tile is another element once they move between the large
  // place and the strip: looked up after each drawing, before it is seen.
  const [tiles, setTiles] = useState<(Element | null)[]>([])
  useLayoutEffect(() => {
    const now = shown.map((s) => full?.querySelector(`.call-tile[data-identity="${CSS.escape(s.who)}"]:not([data-screen])`) ?? null)
    if (now.length !== tiles.length || now.some((t, i) => t !== tiles[i])) setTiles(now)
  })
  useDismiss(open, () => setOpen(false), box, button)
  useEffect(() => {
    if (!open) return
    button.current = box.current!.querySelector('.call-ctl')
    box.current!.querySelector<HTMLElement>('.call-emoji button')?.focus()
  }, [open])
  const keys = (e: KeyboardEvent<HTMLElement>) => {
    const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key]
    if (!step) return
    e.preventDefault()
    const all = [...e.currentTarget.querySelectorAll<HTMLElement>('button')]
    all[(all.indexOf(document.activeElement as HTMLElement) + step + all.length) % all.length].focus()
  }
  return (
    <span ref={box} className="call-react">
      <Ctl big icon="emoji" label="React" active={open} onClick={() => setOpen(!open)} />
      {open && (
        <span className="call-emoji" role="group" aria-label="Reactions" data-surface="menu" onKeyDown={keys}>
          {re.EMOJI.map(([e, name]) => <button key={e} type="button" aria-label={name} title={name} onClick={() => { re.react(e); button.current?.focus(); setOpen(false) }}>{e}</button>)}
        </span>
      )}
      {shown.map((s, i) => {
        const tile = tiles[i]
        const name = re.EMOJI.find(([e]) => e === s.emoji)?.[1]
        return tile && createPortal(<span className="call-reaction" role="img" aria-label={name}>{s.emoji}</span>, tile, String(s.n))
      })}
    </span>
  )
}

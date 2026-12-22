// A stack (column) and its cards' tiles. A long stack is windowed: only
// the tiles near the visible part are drawn, at offsets worked out from
// each tile's measured height (an estimate until it has been drawn), so
// a stack of a thousand cards draws a dozen or so. Each stack tells the
// drag (drag.ts) how to turn a pointer's height into a drop index.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from 'react'
import { Avatar } from '../../ui/ui'
import { Icon } from '../../ui/icons'
import { checklist, dapi, dueState, spanText, textOn, type Card, type Label } from './dapi'
import { zones } from './drag'

// A stack longer than this is windowed.
const WINDOW_FROM = 60
// A tile's height before it is measured, and the gap between tiles.
const ESTIMATE = 84
const GAP = 8
// How far beyond the visible part tiles are drawn.
const OVERSCAN = 600

type ListProps = {
  stackId: number
  cards: Card[]
  // over: a drop is aimed before cards[over] (cards.length: at the end).
  over: number | null
  tile: (c: Card) => ReactNode
}

// StackList draws a stack's tiles, windowed when the stack is long.
export function StackList({ stackId, cards, over, tile }: ListProps) {
  const ref = useRef<HTMLDivElement>(null)
  const heights = useRef(new Map<number, number>())
  const [scroll, setScroll] = useState({ top: 0, height: 800 })
  const [measured, setMeasured] = useState(0)
  const windowed = cards.length > WINDOW_FROM

  // Offsets of every tile from the measured heights.
  const tops = useMemo(() => {
    const out = new Array<number>(cards.length + 1)
    let y = 0
    for (let i = 0; i < cards.length; i++) {
      out[i] = y
      y += (heights.current.get(cards[i].id) ?? ESTIMATE) + GAP
    }
    out[cards.length] = y
    return out
    // heights live in a ref; measured counts their changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cards, measured, windowed])
  const topsRef = useRef(tops)
  topsRef.current = tops
  const cardsRef = useRef(cards)
  cardsRef.current = cards

  // One observer for the drawn tiles of a windowed stack: a height that
  // changed redraws with the new offsets (once a frame at most).
  const observer = useMemo(() => {
    if (!windowed || typeof ResizeObserver === 'undefined') return null
    let raf = 0
    return new ResizeObserver((entries) => {
      let changed = false
      for (const e of entries) {
        const id = Number((e.target as HTMLElement).dataset.card)
        const h = (e.target as HTMLElement).offsetHeight
        if (h && heights.current.get(id) !== h) {
          heights.current.set(id, h)
          changed = true
        }
      }
      if (changed && !raf) raf = requestAnimationFrame(() => { raf = 0; setMeasured((n) => n + 1) })
    })
  }, [windowed])
  useEffect(() => () => observer?.disconnect(), [observer])
  const measure = useCallback((el: HTMLElement | null) => {
    if (el && observer) observer.observe(el)
  }, [observer])

  useLayoutEffect(() => {
    const el = ref.current
    if (el) setScroll({ top: el.scrollTop, height: el.clientHeight })
  }, [windowed])

  // The drop index under a pointer's height.
  useEffect(() => {
    const el = ref.current
    if (!el) return
    zones.set(stackId, {
      el,
      indexAt: (clientY) => {
        const r = el.getBoundingClientRect()
        const list = cardsRef.current
        if (windowed) {
          const y = clientY - r.top + el.scrollTop
          const t = topsRef.current
          for (let i = 0; i < list.length; i++) if (y < t[i] + (t[i + 1] - t[i]) / 2) return i
          return list.length
        }
        const tiles = el.querySelectorAll<HTMLElement>('[data-card]')
        for (let i = 0; i < tiles.length; i++) {
          const tr = tiles[i].getBoundingClientRect()
          if (clientY < tr.top + tr.height / 2) return i
        }
        return tiles.length
      },
    })
    return () => { zones.delete(stackId) }
  }, [stackId, windowed])

  if (!windowed) {
    return (
      <div className="deck-cards" ref={ref} data-stack-list={stackId}>
        {cards.map((c, i) => (
          <div key={c.id} data-card={c.id} className="deck-slot">
            {over === i && <div className="deck-drop-line" />}
            {tile(c)}
          </div>
        ))}
        {over === cards.length && <div className="deck-drop-line" />}
      </div>
    )
  }
  const from = Math.max(0, tops.findIndex((_, i) => i < cards.length && tops[i + 1] > scroll.top - OVERSCAN))
  let to = from
  while (to < cards.length && tops[to] < scroll.top + scroll.height + OVERSCAN) to++
  return (
    <div className="deck-cards windowed" ref={ref} data-stack-list={stackId}
      onScroll={(e) => setScroll({ top: e.currentTarget.scrollTop, height: e.currentTarget.clientHeight })}>
      <div className="deck-window" style={{ height: tops[cards.length] }}>
        {cards.slice(from, to).map((c, k) => (
          <div key={c.id} data-card={c.id} ref={measure} className="deck-slot" style={{ top: tops[from + k] }}>{tile(c)}</div>
        ))}
        {over !== null && <div className="deck-drop-line" style={{ position: 'absolute', left: 0, right: 0, top: Math.max(0, tops[Math.min(over, cards.length)] - GAP / 2 - 2) }} />}
      </div>
    </div>
  )
}

type TileProps = {
  card: Card
  labels: Map<number, Label>
  dragging: boolean
  grabbed: boolean
  canEdit: boolean
  onOpen: () => void
  onMenu: (e: React.MouseEvent) => void
  onPointerDown: (e: PointerEvent<HTMLElement>) => void
  onKeyDown: (e: KeyboardEvent<HTMLElement>) => void
}

// CardTile is a card as a stack shows it, as Deck's: its cover picture
// (a thumbnail Files made, loaded when the tile comes near the screen),
// the title, its labels, then a row of what it has (dates, description,
// comments, checklist, attachments, links) and its people. Enter or a
// click opens it; Space picks it up to move it with the arrows.
export function CardTile({ card: c, labels, dragging, grabbed, canEdit, onOpen, onMenu, onPointerDown, onKeyDown }: TileProps) {
  const list = checklist(c.description)
  const due = dueState(c.dueAt, !!c.doneAt)
  const dates = due ?? (c.startAt ? 'later' : null)
  const people = c.assignees.slice(0, 3)
  return (
    <article className={`deck-card${dragging ? ' dragging' : ''}${grabbed ? ' grabbed' : ''}${c.doneAt ? ' done' : ''}`} tabIndex={0}
      aria-label={c.title} aria-roledescription={canEdit ? 'Card, press Space to move' : 'Card'}
      onClick={onOpen} onKeyDown={onKeyDown} onPointerDown={canEdit ? onPointerDown : undefined} onContextMenu={onMenu}>
      {c.cover ? <Cover id={c.cover} /> : null}
      <div className="deck-card-top">
        <h3 className="deck-card-title">{c.doneAt && <Icon name="check" size={16} />}{c.title}</h3>
        <button type="button" className="icon-btn deck-card-more" aria-label={`Actions for ${c.title}`}
          onPointerDown={(e) => e.stopPropagation()} onClick={(e) => { e.stopPropagation(); onMenu(e) }}><Icon name="more" size={18} /></button>
      </div>
      {c.labels.length > 0 && (
        <ul className="deck-labels" aria-label="Labels">
          {c.labels.map((id) => labels.get(id)).filter(Boolean).map((l) => (
            <li key={l!.id} style={{ background: '#' + l!.color, color: textOn(l!.color) }}>{l!.title}</li>
          ))}
        </ul>
      )}
      {(dates || c.description || c.comments > 0 || list.total > 0 || c.attachments > 0 || c.links > 0 || people.length > 0) && (
        <div className="deck-card-meta">
          {dates && (
            <span className={`deck-due ${dates}`} title={[c.startAt && 'Starts ' + new Date(c.startAt).toLocaleString(), c.dueAt && 'Due ' + new Date(c.dueAt).toLocaleString()].filter(Boolean).join(', ')}>
              <Icon name="clock" size={16} />{spanText(c.startAt, c.dueAt)}
            </span>
          )}
          {c.description && list.total === 0 && <span className="deck-meta-icon" title="Description"><Icon name="text" size={16} /></span>}
          {c.comments > 0 && <span className="deck-meta-icon" title={`${c.comments} comments`}><Icon name="chat" size={16} />{c.comments}</span>}
          {list.total > 0 && <span className={`deck-meta-icon${list.done === list.total ? ' complete' : ''}`} title="Checklist"><Icon name="checkSquare" size={16} />{list.done}/{list.total}</span>}
          {c.attachments > 0 && <span className="deck-meta-icon" title={`${c.attachments} attachments`}><Icon name="paperclip" size={16} />{c.attachments}</span>}
          {c.links > 0 && <span className="deck-meta-icon" title={`${c.links} linked ${c.links === 1 ? 'card' : 'cards'}`}><Icon name="link" size={16} />{c.links}</span>}
          {people.length > 0 && (
            <span className="deck-avatars" aria-label={'Assigned to ' + c.assignees.map((a) => a.name).join(', ')}>
              {people.map((a) => <span key={a.kind + a.id} title={a.name}><Avatar name={a.name ?? '?'} size={26} /></span>)}
              {c.assignees.length > 3 && <span className="deck-more-people">+{c.assignees.length - 3}</span>}
            </span>
          )}
        </div>
      )}
    </article>
  )
}

// Cover is a card's picture on its tile: a fixed height (so a windowed
// stack's estimate holds and nothing jumps as it loads), cropped to fill,
// loaded lazily; one that cannot be shown (its file gone) takes no room.
function Cover({ id }: { id: number }) {
  const [failed, setFailed] = useState(false)
  if (failed) return null
  return <img className="deck-cover" src={dapi.thumbURL(id, 512)} alt="" loading="lazy" decoding="async" draggable={false} onError={() => setFailed(true)} />
}

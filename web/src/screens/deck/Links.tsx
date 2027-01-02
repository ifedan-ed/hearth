// A card's links to other cards, in its details: the linked cards (on
// any board the reader can open), each opening on a click, and "Link a
// card", which finds cards by their words with Deck's own search and
// links the one picked. A link shows on both cards (internal/deck,
// links.go); the list is read again when the event stream says the card
// changed (tick) or its count moved.
import { useEffect, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { Link } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { Button, ErrorText, IconButton, toast } from '../../ui/ui'
import { dapi, type Card, type CardLinks } from './dapi'

type Found = { id: number; boardId: number; title: string; board: string; stack: string }

export function Links({ card, tick, canEdit }: { card: Card; tick: number; canEdit: boolean }) {
  const [links, setLinks] = useState<CardLinks | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [finding, setFinding] = useState(false)
  const [q, setQ] = useState('')
  const [found, setFound] = useState<Found[]>([])
  const latest = useRef(0)
  const load = async () => {
    const n = ++latest.current
    try {
      const l = await dapi.links(card.id)
      if (n !== latest.current) return
      setLinks(l)
      setError(null)
    } catch (e) {
      if (n === latest.current) setError(e)
    }
  }
  // Nothing to ask for while the card has no links (most cards).
  useEffect(() => {
    if (card.links > 0) void load()
    else setLinks({ cards: [], hidden: 0 })
  }, [card.id, card.links, tick])

  // Search as the words are typed, the latest answer kept.
  useEffect(() => {
    const words = q.trim()
    if (words.length < 2) { setFound([]); return }
    let current = true
    const t = setTimeout(() => {
      void dapi.search(words).then((r) => {
        if (current) setFound((r.cards ?? []).filter((c) => c.id !== card.id))
      }, () => { if (current) setFound([]) })
    }, 200)
    return () => { current = false; clearTimeout(t) }
  }, [q, card.id])

  const act = async (fn: () => Promise<unknown>) => {
    try {
      await fn()
      await load()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
  }
  const linked = new Set(links?.cards.map((c) => c.id))
  const list = links?.cards ?? []
  return (
    <div className="deck-links">
      <ErrorText error={error} />
      {list.length > 0 && (
        <ul className="deck-link-list" aria-label="Linked cards">
          {list.map((l) => (
            <li key={l.id} className={l.done || l.archived ? 'done' : ''}>
              <span className="deck-dot" style={{ background: '#' + l.boardColor }} />
              <Link className="deck-link-text" href={`/deck/board/${l.boardId}/card/${l.id}`}>
                <span className="deck-link-title">{l.title}</span>
                <span className="muted">{l.board} · {l.stack}{l.archived ? ' · Archived' : l.done ? ' · Done' : ''}</span>
              </Link>
              {canEdit && <IconButton icon="x" label={`Unlink ${l.title}`} onClick={() => void act(() => dapi.unlink(card.id, l.id))} />}
            </li>
          ))}
        </ul>
      )}
      {links && links.hidden > 0 && <p className="muted">{links.hidden === 1 ? 'One more linked card, on a board you cannot open' : `${links.hidden} more linked cards, on boards you cannot open`}</p>}
      {list.length === 0 && !links?.hidden && !canEdit && <span className="muted">None</span>}
      {canEdit && (finding ? (
        <div className="deck-link-find">
          <input type="search" aria-label="Find a card to link" placeholder="Find a card" value={q} autoFocus maxLength={200}
            onChange={(e) => setQ(e.target.value)} onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); setFinding(false); setQ('') } }} />
          {found.length > 0 && (
            <ul className="deck-pick" aria-label="Cards found">
              {found.map((f) => (
                <li key={f.id}>
                  <button type="button" className="deck-pick-row" disabled={linked.has(f.id)} onClick={() => void act(async () => {
                    await dapi.link(card.id, f.id)
                    setFinding(false)
                    setQ('')
                  })}>
                    <Icon name="deck" size={20} />
                    <span className="deck-pick-name">{f.title}<span className="muted"> · {f.board} · {f.stack}</span></span>
                    {linked.has(f.id) && <Icon name="check" size={18} label="Linked" />}
                  </button>
                </li>
              ))}
            </ul>
          )}
          <div className="actions"><Button onClick={() => { setFinding(false); setQ('') }}>Cancel</Button></div>
        </div>
      ) : (
        <Button kind="ghost" icon="link" className="deck-link-add" onClick={() => setFinding(true)}>Link a card</Button>
      ))}
    </div>
  )
}

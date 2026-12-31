// Deck cards in Tasks: the open cards with a due date assigned to you (or
// to nobody) on every board you can read, as Microsoft To Do's
// "Assigned to me" lists Planner's tasks beside one's own. Overdue first,
// then by day; the circle marks a card done on its board, and the row
// opens the card in Deck. Read when the view opens and again when a
// board changes (the "deck" events); nothing loads with Tasks itself.
import { useCallback, useEffect, useState } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { on } from '../../lib/events'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { Empty, Loading, toast } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { Dot } from '../pim/collections'
import { dayTitle, todayKey } from './tapi'

type DueCard = Schemas['DeckDueCard']

const dayOf = (iso: string) => new Date(iso).toLocaleDateString('sv')
const timeOf = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })

export function DeckCards() {
  const [cards, setCards] = useState<DueCard[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const load = useCallback(async () => {
    try {
      setCards((await api<Schemas['DeckDueOutBody']>('GET', '/deck/upcoming')).cards ?? [])
      setError(null)
    } catch (e) {
      setError(e)
    }
  }, [])
  useEffect(() => {
    void load()
    let t: ReturnType<typeof setTimeout> | undefined
    const off = on('deck', () => { clearTimeout(t); t = setTimeout(() => void load(), 300) })
    return () => { off(); clearTimeout(t) }
  }, [load])

  // done marks a card done on its board; Undo opens it again.
  const done = async (c: DueCard, finished: boolean) => {
    setCards((xs) => (finished ? xs?.filter((x) => x.id !== c.id) ?? null : xs))
    try {
      await api('PATCH', `/deck/cards/${c.id}`, { done: finished })
      if (finished) toast(`${c.title} done`, { label: 'Undo', run: () => void done(c, false) })
      else void load()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not save that')
      void load()
    }
  }

  if (error) return <NotNow error={error} retry={load} />
  if (!cards) return <Loading />
  if (!cards.length) return <Empty icon="deck" text="No cards due" />
  const today = todayKey()
  const groups: { key: string; title: string; late: boolean; cards: DueCard[] }[] = []
  for (const c of cards) {
    const day = dayOf(c.dueAt)
    const key = day < today ? 'late' : day
    let g = groups.find((x) => x.key === key)
    if (!g) groups.push(g = { key, title: key === 'late' ? 'Overdue' : dayTitle(key), late: key === 'late', cards: [] })
    g.cards.push(c)
  }
  return (
    <>
      {groups.map((g) => (
        <section key={g.key} className="tgroup" aria-label={g.title}>
          <div className={`tgroup-head${g.late ? ' late' : ''}`}>
            <h2>{g.title}</h2>
            <span className="muted">{g.cards.length}</span>
          </div>
          <ul className="tlist" aria-label={`Cards: ${g.title}`}>
            {g.cards.map((c) => (
              <li key={c.id} className="trow" onClick={(e) => {
                if (!(e.target as Element).closest('.tcheck')) navigate(`/deck/board/${c.boardId}/card/${c.id}`)
              }}>
                <button className="tcheck" role="checkbox" aria-checked={false} aria-label={`Mark “${c.title}” as done`}
                  onClick={(e) => { e.stopPropagation(); void done(c, true) }}>
                  <Icon name="circle" size={22} />
                </button>
                <button type="button" className="ttext" aria-label={`Open “${c.title}” in Deck`}>
                  <span className="ttitle">{c.title}</span>
                  <span className="tmeta">
                    <span className="tlistname"><Dot color={'#' + c.boardColor} />{c.board} / {c.stack}</span>
                    <span className={`tdue${g.late ? ' late' : ''}`}><Icon name="calendarDay" size={14} />{g.late ? new Date(c.dueAt).toLocaleDateString(undefined, { day: 'numeric', month: 'short' }) + ' ' : ''}{timeOf(c.dueAt)}</span>
                  </span>
                </button>
              </li>
            ))}
          </ul>
        </section>
      ))}
    </>
  )
}

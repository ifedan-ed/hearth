// Upcoming cards, as Deck's: the open cards with a due date assigned to
// one (or to nobody) on every board, in columns by when they fall due:
// overdue, today, tomorrow, the next seven days, later.
import { useCallback, useEffect, useState } from 'react'
import { useRetryOnline } from '../../lib/online'
import { on, onCatchUp } from '../../lib/events'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { Empty, Loading } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { dapi, dueText, type DueCard } from './dapi'

const groups = ['Overdue', 'Today', 'Tomorrow', 'Next 7 days', 'Later'] as const

// groupOf puts a due time in its column.
export function groupOf(due: string, now = new Date()): (typeof groups)[number] {
  const t = new Date(due)
  if (t.getTime() < now.getTime()) return 'Overdue'
  const day = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
  const n = Math.round((day(t) - day(now)) / 864e5)
  return n === 0 ? 'Today' : n === 1 ? 'Tomorrow' : n < 8 ? 'Next 7 days' : 'Later'
}

export function Upcoming() {
  const [cards, setCards] = useState<DueCard[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const load = useCallback(() => dapi.upcoming().then((c) => { setCards(c); setError(null) }, setError), [])
  useRetryOnline(error, load)
  useEffect(() => {
    void load()
    let t: ReturnType<typeof setTimeout> | undefined
    const off = on('deck', () => { clearTimeout(t); t = setTimeout(load, 300) })
    const back = onCatchUp(() => void load())
    return () => { off(); back(); clearTimeout(t) }
  }, [load])
  if (error && !cards) return <NotNow error={error} retry={load} />
  if (!cards) return <Loading />
  if (!cards.length) return <Empty icon="calendarDay" text="No upcoming cards" />
  return (
    <div className="deck-stacks upcoming">
      {groups.map((g) => {
        const list = cards.filter((c) => groupOf(c.dueAt) === g)
        if (!list.length) return null
        return (
          <section key={g} className="deck-stack" aria-label={g}>
            <header className="deck-stack-head"><h2>{g}</h2><span className="deck-count">{list.length}</span></header>
            <div className="deck-cards">
              {list.map((c) => (
                <div key={c.id} className="deck-slot">
                  <article className="deck-card" tabIndex={0} aria-label={c.title} onClick={() => navigate(`/deck/board/${c.boardId}/card/${c.id}`)}
                    onKeyDown={(e) => { if (e.key === 'Enter') navigate(`/deck/board/${c.boardId}/card/${c.id}`) }}>
                    <h3 className="deck-card-title">{c.title}</h3>
                    <div className="deck-card-meta">
                      <span className={`deck-due ${g === 'Overdue' ? 'overdue' : g === 'Today' ? 'soon' : 'later'}`}><Icon name="clock" size={16} />{dueText(c.dueAt)}</span>
                      <span className="deck-card-board"><span className="deck-dot" style={{ background: '#' + c.boardColor }} />{c.board} › {c.stack}</span>
                    </div>
                  </article>
                </div>
              ))}
            </div>
          </section>
        )
      })}
    </div>
  )
}

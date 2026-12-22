// Filtering a board's cards (board.ts, passes): by label, by who they
// are assigned to (you first, then the board's people, groups and teams,
// and nobody) and by due date (overdue, this week, none), worked out in
// the browser over the cards already loaded, so each tick shows at once.
// The choices are a dialog (a sheet on a phone); what is on shows as
// chips under the board's title, each taken off with its x, as Planner
// and Linear show theirs.
import { useMemo } from 'react'
import { Icon } from '../../ui/icons'
import { Button, Dialog } from '../../ui/ui'
import { filterCount, NOBODY, noFilter, personKey, type CardFilter, type DueSpan } from './board'
import { textOn, type BoardView } from './dapi'

const spans: { id: DueSpan; label: string }[] = [
  { id: 'overdue', label: 'Overdue' },
  { id: 'week', label: 'Due in the next 7 days' },
  { id: 'none', label: 'No due date' },
]

type Choice = { key: string; name: string }

// people are those cards can be assigned to, you first, then nobody.
function people(view: BoardView, me: number): Choice[] {
  const mine = view.people.find((p) => p.id === me)
  const out: Choice[] = mine ? [{ key: personKey({ kind: 'user', id: me }), name: 'Me' }] : []
  for (const p of view.people) if (p.id !== me) out.push({ key: personKey({ kind: 'user', id: p.id }), name: p.name })
  for (const a of view.acl) {
    if (a.subject.kind !== 'user') out.push({ key: personKey(a.subject), name: `${a.subject.name ?? ''} (${a.subject.kind})` })
  }
  out.push({ key: NOBODY, name: 'Nobody' })
  return out
}

function toggle<T>(list: T[], x: T): T[] {
  return list.includes(x) ? list.filter((y) => y !== x) : [...list, x]
}

type Props = { view: BoardView; me: number; filter: CardFilter; onChange: (f: CardFilter) => void }

export function FilterDialog({ open, view, me, filter, onChange, onClose }: Props & { open: boolean; onClose: () => void }) {
  const choices = useMemo(() => people(view, me), [view, me])
  return (
    <Dialog open={open} title="Filter cards" onClose={onClose}>
      <div className="deck-filter-form">
        <fieldset>
          <legend>Due</legend>
          {spans.map((s) => (
            <label key={s.id} className="deck-check">
              <input type="checkbox" checked={filter.due.includes(s.id)} onChange={() => onChange({ ...filter, due: toggle(filter.due, s.id) })} />
              {s.label}
            </label>
          ))}
        </fieldset>
        {view.labels.length > 0 && (
          <fieldset>
            <legend>Labels</legend>
            {view.labels.map((l) => (
              <label key={l.id} className="deck-check">
                <input type="checkbox" checked={filter.labels.includes(l.id)} onChange={() => onChange({ ...filter, labels: toggle(filter.labels, l.id) })} />
                <span className="deck-label-chip" style={{ background: '#' + l.color, color: textOn(l.color) }}>{l.title}</span>
              </label>
            ))}
          </fieldset>
        )}
        <fieldset>
          <legend>Assigned to</legend>
          {choices.map((c) => (
            <label key={c.key} className="deck-check">
              <input type="checkbox" checked={filter.people.includes(c.key)} onChange={() => onChange({ ...filter, people: toggle(filter.people, c.key) })} />
              {c.name}
            </label>
          ))}
        </fieldset>
      </div>
      <div className="actions">
        <Button disabled={!filterCount(filter)} onClick={() => onChange(noFilter)}>Clear</Button>
        <Button kind="primary" onClick={onClose}>Done</Button>
      </div>
    </Dialog>
  )
}

// FilterChips are the filters on, each with its x, and Clear.
export function FilterChips({ view, me, filter, onChange }: Props) {
  const names = useMemo(() => new Map(people(view, me).map((c) => [c.key, c.name])), [view, me])
  const chips: { key: string; text: string; off: () => void }[] = [
    ...filter.due.map((d) => ({ key: 'd' + d, text: spans.find((s) => s.id === d)!.label, off: () => onChange({ ...filter, due: filter.due.filter((x) => x !== d) }) })),
    ...filter.labels.map((l) => ({ key: 'l' + l, text: view.labels.find((x) => x.id === l)?.title ?? 'Label', off: () => onChange({ ...filter, labels: filter.labels.filter((x) => x !== l) }) })),
    ...filter.people.map((p) => ({ key: 'p' + p, text: names.get(p) ?? 'Someone', off: () => onChange({ ...filter, people: filter.people.filter((x) => x !== p) }) })),
  ]
  return (
    <div className="deck-filter-chips" role="group" aria-label="Filters on">
      <Icon name="filter" size={18} />
      <div className="chips">
        {chips.map((c) => (
          <span key={c.key} className="chip">
            {c.text}
            <button type="button" aria-label={`Remove filter ${c.text}`} onClick={c.off}><Icon name="x" size={14} /></button>
          </span>
        ))}
      </div>
      <Button kind="ghost" onClick={() => onChange(noFilter)}>Clear filters</Button>
    </div>
  )
}

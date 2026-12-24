// What opens under the header's search field (shell/Search.tsx): the
// searches made last while it is empty, then the results as one types,
// the best first, each kind's first few under its head, and at the foot,
// always in view, the way to all of them or to one kind alone. The field
// keeps the focus and the keys: this hands it what a key does (keys) and
// tells it which row is chosen (say).
import { useEffect, useId, useState, type ReactNode, type RefObject } from 'react'
import type { Boot } from '../../api/client'
import { useRegistry } from '../../shell/registry'
import type { SearchResult } from '../../shell/modules'
import { groupHref } from '../../shell/searchAll'
import { Icon, useMoreIcons, type IconName } from '../../ui/icons'
import { keyOf, kindsOf, useFound } from './found'
import { recentSearches, remember } from './recent'
import { countOf, instead, missing, notesOf, Result } from './Result'
import './box.css'

export type BoxProps = {
  boot: Boot
  text: string
  // A key press; true when it did something.
  keys: RefObject<((key: string) => boolean) | null>
  say: (chosen: string | undefined) => void
  setText: (text: string) => void
  go: (href: string) => void
}

const PAUSE = 150

export default function Box({ boot, text, keys, say, setText, go }: BoxProps) {
  const registry = useRegistry(), term = text.trim(), user = boot.user!.id, id = useId()
  const [found] = useFound(boot, registry, term, { pause: PAUSE, few: 3 })
  const [kinds] = useState(() => kindsOf(registry, boot))
  const [recent, setRecent] = useState(() => recentSearches(user))
  // The row chosen, by its own key: rows are only added under it.
  const [chosen, setChosen] = useState<string>()
  useEffect(() => setChosen(undefined), [term])
  useMoreIcons(true)
  const name = (kind = '') => kinds.find((k) => k.id === kind)?.name ?? kind

  // Every row in the order drawn, which is the order the arrows walk.
  const rows: { key: string; run: () => void }[] = []
  const row = (key: string, run: () => void, children: ReactNode, className?: string, label?: string) => {
    const at = rows.push({ key, run })
    return (
      <li key={key} id={id + at} role="option" className={className} aria-label={label} aria-selected={key === chosen} onClick={run}>{children}</li>
    )
  }
  const link = (key: string, href: string, icon: IconName, label: string, className = 'box-link', aria?: string) =>
    row(key, () => { remember(user, term); go(href) }, <><Icon name={icon} size={18} />{label}</>, className, aria)
  const group = (label: string, items: ReactNode, count = '', key: string | number = label) => (
    <li key={key} role="group" aria-label={label}>
      <span className="box-head" aria-hidden>{label}{count && <span className="box-count">{count}</span>}</span>
      <ul role="none">{items}</ul>
    </li>
  )

  let list: ReactNode = null, note: ReactNode = null
  if (!term) {
    if (recent.length) {
      list = group('Recent searches', <>
        {recent.map((t) => row(`t ${t}`, () => setText(t), <><Icon name="history" size={18} />{t}</>, 'box-link'))}
        {row('clear', () => { remember(user); setRecent([]) }, <><Icon name="x" size={18} />Clear recent searches</>, 'box-link box-quiet')}
      </>)
    }
  } else if (found) {
    const result = (r: SearchResult, kind?: string) =>
      row(keyOf(r), () => { remember(user, term); go(r.href) }, <Result r={r} term={term} kind={kind} />)
    const other = instead(term, boot.apps.map((a) => a.id))
    if (found.best.length) {
      list = <>
        {group('Best matches', found.best.map((r) => result(r, name(r.in))))}
        {found.sections.map((s, i) => group(s.again ? `More in ${name(s.id)}` : name(s.id), s.items.map((r) => result(r)), s.again ? '' : countOf(found.kinds.get(s.id)), i))}
        <li role="group" aria-label="Show all" className="box-foot">
          <ul role="none">
            {link('all', groupHref(term), 'search', 'All results', 'box-chip')}
            {kinds.filter((k) => found.kinds.get(k.id)?.items.length).map((k) => {
              const label = `${k.name} ${countOf(found.kinds.get(k.id))}`
              return link(`all ${k.id}`, groupHref(term, k.id), k.icon, label, 'box-chip', `${label}, show all`)
            })}
          </ul>
        </li>
      </>
    } else if (found.done && other) list = link('instead', other.href, 'search', other.label)
    const said = [!found.best.length && (found.done ? 'Nothing found' : 'Searching…'), found.done && missing(found.failed), found.done && !found.best.length && notesOf(found)[0]].filter(Boolean)
    if (said.length) note = <p className="box-note" role="status">{said.join(' · ')}</p>
  }

  keys.current = (key) => {
    const at = rows.findIndex((r) => r.key === chosen)
    // Enter with nothing chosen is the field's: it opens the search page.
    if (key === 'Enter' && at < 0) remember(user, term)
    else if (key === 'Enter') rows[at].run()
    else if (key === 'ArrowDown') setChosen(rows[Math.min(at + 1, rows.length - 1)]?.key)
    else if (key === 'ArrowUp') setChosen(rows[at - 1]?.key)
    else return false
    return key !== 'Enter' || at >= 0
  }
  useEffect(() => () => { keys.current = null }, [keys])
  const at = rows.findIndex((r) => r.key === chosen) + 1, option = at ? id + at : undefined
  useEffect(() => {
    say(option)
    if (option) document.getElementById(option)?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }, [option, say])

  if (!list && !note) return null
  return (
    // A press here leaves the focus in the field.
    <div className="popover search-results" data-surface="popover" onMouseDown={(e) => e.preventDefault()}>
      {note}
      {list && <ul id="search-results" role="listbox" aria-label="Search results">{list}</ul>}
    </div>
  )
}

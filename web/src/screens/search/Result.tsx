// One result as the header's box and the search page both draw it: what
// it is at a glance, its name with the words marked, where it is and
// when, and the passage the words are in. A result found by its name has
// its passage on the line under it, so it keeps its height when the
// passage comes later than the name.
import type { SearchResult } from '../../shell/modules'
import { marked } from '../../shell/marked'
import { groupHref } from '../../shell/searchAll'
import { ago } from '../../lib/format'
import { Icon } from '../../ui/icons'
import { Avatar } from '../../ui/ui'
import { marksOf, nameScore, near } from './marks'
import type { Found } from './found'
import './result.css'

const month = new Intl.DateTimeFormat(undefined, { month: 'short', timeZone: 'UTC' })
const date = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })
const WEEK = 7 * 86400_000
const whenOf = (iso: string) => (Date.now() - new Date(iso).getTime() < WEEK ? ago(iso) : date.format(new Date(iso)))

// Mark is an event's day, a person's initials, or the icon of its type in
// the type's colour.
function Mark({ r }: { r: SearchResult }) {
  if (r.icon === 'user') return <Avatar name={r.title} size={36} />
  if (r.icon === 'calendar' && r.date) {
    const d = new Date(r.date)
    return <span className="found-mark found-day" aria-hidden><small>{month.format(d)}</small>{d.getUTCDate()}</span>
  }
  return <span className="found-mark" data-type={r.icon}><Icon name={r.icon} size={20} /></span>
}

/** Result is a result's content, for the link or the option it stands in.
 *  kind: said at its end where kinds are mixed. */
export function Result({ r, term, kind }: { r: SearchResult; term: string; kind?: string }) {
  const named = nameScore(r.title, term) > 0
  // An event's or a task's text begins with its name: that says nothing new.
  const passage = !!r.snippet?.marks.length && !(named && r.snippet.text.startsWith(r.title)) && <span className="found-passage">{marked(near(r.snippet))}</span>
  // An event's day is in its place already.
  const facts = [r.sub, r.at, r.date && r.icon !== 'calendar' && whenOf(r.date)].filter(Boolean).join(' · ')
  return (
    <>
      <Mark r={r} />
      <span className="found-text">
        <span className="found-name">{marked(marksOf(r.title, term))}</span>
        <span className="found-facts"><span>{facts}</span>{named && passage}</span>
        {!named && passage}
      </span>
      {kind && <span className="found-kind">{kind}</span>}
    </>
  )
}

/** countOf is a kind's count as it is said: "8+" when there are more. */
export const countOf = (k?: { items: unknown[]; more: boolean }) => (k?.items.length ? `${k.items.length}${k.more ? '+' : ''}` : '')

/** missing says which sources did not answer. */
export const missing = (failed: string[]) => failed.length > 0 && `${failed.join(', ')} did not answer`

/** notesOf are what the sources say of themselves (still indexing, off). */
export const notesOf = (f: Found) => f.groups.flatMap((g) => g.note ?? [])

/** instead is the one thing to try when nothing is found. */
export function instead(term: string, apps: string[], group?: string, when?: string): { label: string; href: string } | null {
  if (when) return { label: 'Search any time', href: groupHref(term, group) }
  if (group) return { label: 'Search everything', href: groupHref(term) }
  const words = term.split(/\s+/)
  if (words.length > 1) {
    const word = words.reduce((a, b) => (b.length > a.length ? b : a))
    return { label: `Search for “${word}” alone`, href: groupHref(word) }
  }
  return apps.includes('copilot') ? { label: 'Ask the Copilot', href: `/copilot?ask=${encodeURIComponent(term)}` } : null
}

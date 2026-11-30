// RecipientSearch is Hearth's people picker: one search box that finds
// people (guests by their exact name), groups, one's own teams, and an
// email address (a link by mail, or a guest) or someone on another
// server typed in full
// (GET /shares/recipients), with keyboard choice. Files' sharing and
// Deck's board sharing and card assignment pick from it; each says which
// kinds it takes.
import { useEffect, useId, useState } from 'react'
import { api, type Schemas } from '../api/client'
import { Icon } from '../ui/icons'
import { Avatar } from '../ui/ui'
import './recipients.css'

export type RecipientKind = 'user' | 'group' | 'team' | 'email' | 'guest' | 'remote'

// Recipient is what was picked: a person, group or team by id, or an
// address typed in full.
export type Recipient = { kind: RecipientKind; id?: number; address?: string; label: string; sub: string; guest?: boolean }

type Props = {
  label: string
  placeholder: string
  kinds: RecipientKind[]
  // onPick returns true when the pick was taken (the box then empties).
  onPick: (r: Recipient) => Promise<boolean>
  // skip: those already chosen, left out of the results.
  skip?: (r: Recipient) => boolean
}

export function RecipientSearch({ label, placeholder, kinds, onPick, skip }: Props) {
  const [q, setQ] = useState('')
  const [res, setRes] = useState<Schemas['Recipients'] | null>(null)
  const [sel, setSel] = useState(0)
  const id = useId()
  useEffect(() => {
    const term = q.trim()
    if (!term) return setRes(null)
    const t = setTimeout(async () => {
      try {
        setRes(await api<Schemas['Recipients']>('GET', `/shares/recipients?q=${encodeURIComponent(term)}`))
        setSel(0)
      } catch {
        setRes(null)
      }
    }, 150)
    return () => clearTimeout(t)
  }, [q])

  const want = (k: RecipientKind) => kinds.includes(k)
  let options: Recipient[] = []
  if (want('user')) for (const p of res?.people ?? []) options.push({ kind: 'user', id: p.id, label: p.name, sub: p.guest ? 'Guest' : p.sub ?? '', guest: p.guest })
  if (want('group')) for (const g of res?.groups ?? []) options.push({ kind: 'group', id: g.id, label: g.name, sub: 'Group' })
  if (want('team')) for (const t of res?.teams ?? []) options.push({ kind: 'team', id: t.id, label: t.name, sub: 'Team' })
  if (want('email') && res?.email) options.push({ kind: 'email', address: res.email, label: res.email, sub: 'Mail' })
  // An address that is no one listed: shared with as a guest, who signs
  // in with a code mailed there (Files' sharing).
  if (want('guest') && res?.email && !(res.people ?? []).some((p) => p.sub?.toLowerCase() === res.email || p.name.toLowerCase() === res.email)) options.push({ kind: 'guest', address: res.email, label: res.email, sub: 'Guest' })
  if (want('remote') && res?.remote) options.push({ kind: 'remote', address: res.remote, label: res.remote, sub: 'Other server' })
  if (skip) options = options.filter((o) => !skip(o))

  const pick = async (o: Recipient) => {
    if (await onPick(o)) {
      setQ('')
      setRes(null)
    }
  }
  return (
    <div className="share-search">
      <label htmlFor={id} className="share-search-label">{label}</label>
      <div className="share-search-box">
        <Icon name="search" size={18} />
        <input id={id} type="search" autoComplete="off" value={q} placeholder={placeholder}
          role="combobox" aria-expanded={options.length > 0} aria-controls={id + '-list'} onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'ArrowDown') { e.preventDefault(); setSel((s) => Math.min(s + 1, options.length - 1)) }
            else if (e.key === 'ArrowUp') { e.preventDefault(); setSel((s) => Math.max(s - 1, 0)) }
            else if (e.key === 'Enter' && options[sel]) { e.preventDefault(); void pick(options[sel]) }
            else if (e.key === 'Escape' && q) { e.stopPropagation(); setQ('') }
          }} />
      </div>
      {q.trim() !== '' && res !== null && (
        <ul className="share-options" id={id + '-list'} role="listbox">
          {options.length === 0 ? <li className="muted">No results</li> : options.map((o, i) => (
            <li key={o.kind + (o.id ?? o.address)} role="option" aria-selected={i === sel} onMouseDown={(e) => { e.preventDefault(); void pick(o) }}>
              <Avatar name={o.label} size={26} />
              <span className="share-option-name">{o.label}</span>
              <span className="muted">{o.sub}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

// A recipient field: addresses as chips (a chip's name opens its card:
// the address and Copy address), typed or pasted text turned into
// addresses on comma, Enter or leaving the field, and suggestions from
// the directory, Hearth Contacts and Other contacts (the server's one
// ranking), then people in mail already on the page.
import { useEffect, useRef, useState, type KeyboardEvent, type RefObject } from 'react'
import { Icon } from '../../ui/icons'
import { displayName, formatAddress, isEmail, parseAddressList } from './core/address'
import { searchContacts } from './core/api'
import { mergeSuggestions, recentPeople, type Suggestion } from './core/suggest'
import { Person } from './Person'
import type { EmailAddress } from './core/types'
import '../../ui/shared.css'

export function Recipients({ label, value, onChange, autoFocus, typed }: { label: string, value: EmailAddress[], onChange: (v: EmailAddress[]) => void, autoFocus?: boolean, typed?: RefObject<Record<string, string>> }) {
  const [text, setText] = useState('')
  const [hits, setHits] = useState<Suggestion[]>([])
  // The suggestion the arrows are on, by its address, so that it stays the
  // same person when more come; '' is the first.
  const [on, setOn] = useState('')
  const sel = Math.max(0, hits.findIndex((h) => h.email === on))
  const input = useRef<HTMLInputElement>(null)
  // What is typed and not yet a recipient, for Send (Composer.tsx).
  useEffect(() => { if (typed) typed.current[label] = text }, [typed, label, text])

  useEffect(() => {
    setOn('')
    const term = text.trim()
    if (term.length < 1) {
      setHits([])
      return
    }
    let gone = false
    const chosen = value.map((a) => a.email)
    setHits(mergeSuggestions([], recentPeople(term), chosen))
    const t = setTimeout(async () => {
      const contacts = await searchContacts(term).catch(() => [])
      if (!gone) setHits(mergeSuggestions(contacts.map((c) => ({ name: c.name, email: c.email, source: c.kind })), recentPeople(term), chosen))
    }, 120)
    return () => {
      gone = true
      clearTimeout(t)
    }
  }, [text, value])

  const take = (raw: string) => {
    const { addresses, rest } = parseAddressList(raw)
    const seen = new Set(value.map((a) => a.email.toLowerCase()))
    const added = addresses.filter((a) => !seen.has(a.email.toLowerCase()))
    if (added.length) onChange([...value, ...added])
    setText(rest)
  }
  const taking = useRef(take)
  taking.current = take
  const choose = (s: Suggestion) => {
    onChange([...value, { name: s.name || null, email: s.email }])
    setText('')
    setHits([])
    input.current?.focus()
  }
  const key = (e: KeyboardEvent<HTMLInputElement>) => {
    if (hits.length && e.key === 'ArrowDown') { e.preventDefault(); setOn(hits[Math.min(sel + 1, hits.length - 1)].email) }
    else if (hits.length && e.key === 'ArrowUp') { e.preventDefault(); setOn(hits[Math.max(sel - 1, 0)].email) }
    else if (e.key === 'Enter' || e.key === 'Tab' || e.key === ',' || e.key === ';') {
      // An address written out whole is the one meant, never the first
      // suggestion that happens to hold it (ann@x.org in joann@x.org);
      // one chosen with the arrows still is.
      const whole = isEmail(text) && sel === 0 && hits[0]?.email.toLowerCase() !== text.trim().toLowerCase()
      if (!whole && hits[sel] && e.key !== ',' && e.key !== ';' && text.trim()) { e.preventDefault(); choose(hits[sel]); return }
      if (text.trim()) {
        if (e.key !== 'Tab') e.preventDefault()
        take(text)
      }
    } else if (e.key === 'Backspace' && !text && value.length) onChange(value.slice(0, -1))
  }
  return (
    <div className="mail-rcpt" onClick={() => input.current?.focus()}>
      <span className="mail-rcpt-label">{label}</span>
      <div className="mail-rcpt-chips">
        {value.map((a, i) => (
          <span key={a.email + i} className="mail-chip-addr" title={formatAddress(a)}>
            <Person a={a} brief />
            <button type="button" aria-label={`Remove ${displayName(a)}`} onClick={(e) => { e.stopPropagation(); onChange(value.filter((_, j) => j !== i)) }}><Icon name="x" size={13} /></button>
          </span>
        ))}
        {/* Addresses, never a sign-in: the email keyboard, and nothing for a browser to fill in. */}
        <input ref={input} className={text ? 'typed' : undefined} inputMode="email" aria-label={label} value={text} autoFocus={autoFocus} autoComplete="off" role="combobox" aria-expanded={hits.length > 0}
          onChange={(e) => { const v = e.target.value; if (/[,;]\s*$/.test(v)) take(v); else setText(v) }}
          onPaste={(e) => { const v = e.clipboardData.getData('text'); if (/[,;\n]/.test(v)) { e.preventDefault(); take(text + v) } }}
          onKeyDown={key} onBlur={() => setTimeout(() => {
            // What the field holds by then: gone back to meanwhile, it is
            // still being typed in.
            const el = input.current
            if (!el || document.activeElement === el) return
            if (el.value.trim()) taking.current(el.value)
            setHits([])
          }, 150)} />
      </div>
      {hits.length > 0 && (
        <ul className="mail-rcpt-menu" role="listbox">
          {hits.map((h, i) => (
            <li key={h.email} role="option" aria-selected={i === sel} onMouseDown={(e) => { e.preventDefault(); choose(h) }}>
              <span className="mail-rcpt-name">{h.name || h.email}</span>
              {h.name && <span className="muted">{h.email}</span>}
              {h.source === 'contact' && <Icon name="contacts" size={14} label="In Contacts" />}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

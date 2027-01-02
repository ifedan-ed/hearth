// People cards: how a person shows wherever they appear in the suite
// (contacts, attendees in the calendar, share dialogs, later mail, chat
// and the Spaces people web part). A standalone component with no
// dependency on the contacts screens, so any screen can import it.
//
//   <PersonCard person={p} />                  the card itself
//   <PersonHover person={p}>Ada</PersonHover>  the card on hover or focus
//   await lookupPerson('ada@example.org')      a contact by email, if known
//   forgetPerson('ada@example.org')            after saving them as one
//
// Presence, chat and call have their places on the card but wait for
// chat (Matrix) and calls (LiveKit), phase 9: they show as not yet there.
import { offered } from '../lib/boot'
import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { api } from '../api/client'
import { Link, navigate } from '../lib/router'
import { Icon, type IconName } from '../ui/icons'
import { Avatar } from '../ui/ui'
import { mailHref as toMail, scheduleHref as toMeeting } from './routes'
import './people.css'

// To Hearth's own Mail and Calendar, while the server offers them.
const mailHref = (email: string) => (offered('mail') ? toMail(email) : undefined)
const scheduleHref = (email: string) => (offered('calendar') ? toMeeting(email) : undefined)

export type Presence = 'available' | 'busy' | 'away' | 'offline'

export type Person = {
  name: string
  email?: string
  phone?: string
  org?: string
  title?: string
  // photo is an image address (a contact's photo URL), if there is one.
  photo?: string
  presence?: Presence
  // contact is where the full contact opens, when the person is one.
  contact?: string
}

const presenceText: Record<Presence, string> = { available: 'Available', busy: 'Busy', away: 'Away', offline: 'Offline' }

// PersonActions are the card's buttons: email, schedule a meeting, chat,
// call. Contacts' own page shows them too.
export function PersonActions({ person: p }: { person: Person }) {
  const actions: { icon: IconName; label: string; href?: string; soon?: string }[] = [
    { icon: 'mail', label: 'Send mail', href: p.email ? (mailHref(p.email) ?? `mailto:${p.email}`) : undefined },
    { icon: 'calendarDay', label: 'Schedule a meeting', href: p.email ? scheduleHref(p.email) : undefined },
    { icon: 'chat', label: 'Chat', soon: 'Chat comes with Hearth chat' },
    { icon: 'phone', label: 'Call', href: p.phone ? `tel:${p.phone.replace(/[^\d+]/g, '')}` : undefined },
  ]
  return (
    <div className="person-actions">
      {actions.map((a) => a.href
        ? <a key={a.label} href={a.href} className="person-action" aria-label={`${a.label} ${p.name}`} title={a.label} onClick={(e) => {
          e.stopPropagation()
          // Hearth's own pages open in place, without a page load.
          if (a.href!.startsWith('/') && e.button === 0 && !e.metaKey && !e.ctrlKey) {
            e.preventDefault()
            navigate(a.href!)
          }
        }}><Icon name={a.icon} size={18} /></a>
        : <span key={a.label} className="person-action off" aria-disabled="true" title={a.soon ?? `${a.label}: not known`} aria-label={`${a.label}: ${a.soon ?? 'not available'}`}><Icon name={a.icon} size={18} /></span>)}
    </div>
  )
}

export function PersonCard({ person, compact }: { person: Person; compact?: boolean }) {
  const p = person
  return (
    <div className={`person-card${compact ? ' compact' : ''}`}>
      <div className="person-top">
        <span className="person-photo">
          {p.photo ? <img src={p.photo} alt="" width={56} height={56} /> : <Avatar name={p.name} size={56} />}
          {p.presence && <span className={`presence ${p.presence}`} title={presenceText[p.presence]} aria-label={presenceText[p.presence]} />}
        </span>
        <div className="person-id">
          {p.contact ? <Link href={p.contact} className="person-name">{p.name}</Link> : <span className="person-name">{p.name}</span>}
          {(p.title || p.org) && <span className="person-sub">{[p.title, p.org].filter(Boolean).join(' · ')}</span>}
        </div>
      </div>
      <PersonActions person={p} />
      {!compact && (p.email || p.phone) && (
        <dl className="person-facts">
          {p.email && <><dt><Icon name="mail" size={14} /></dt><dd>{mailHref(p.email) ? <Link href={mailHref(p.email)!}>{p.email}</Link> : <a href={`mailto:${p.email}`}>{p.email}</a>}</dd></>}
          {p.phone && <><dt><Icon name="phone" size={14} /></dt><dd><a href={`tel:${p.phone.replace(/[^\d+]/g, '')}`}>{p.phone}</a></dd></>}
        </dl>
      )}
    </div>
  )
}

// PersonHover shows the card when the pointer rests on its children or
// they have keyboard focus.
export function PersonHover({ person, children }: { person: Person | (() => Promise<Person | null>); children: ReactNode }) {
  const [open, setOpen] = useState(false)
  const [p, setP] = useState<Person | null>(typeof person === 'function' ? null : person)
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const id = useId()
  useEffect(() => () => clearTimeout(timer.current), [])
  const show = () => {
    clearTimeout(timer.current)
    const mine: ReturnType<typeof setTimeout> = setTimeout(async () => {
      if (!p && typeof person === 'function') setP(await person().catch(() => null))
      // Left meanwhile, it stays closed.
      if (timer.current === mine) setOpen(true)
    }, 350)
    timer.current = mine
  }
  const hide = () => {
    clearTimeout(timer.current)
    timer.current = setTimeout(() => setOpen(false), 150)
  }
  return (
    <span className="person-hover" onMouseEnter={show} onMouseLeave={hide} onFocus={show} onBlur={hide} aria-describedby={open ? id : undefined}>
      {children}
      {open && p && <span role="tooltip" id={id} className="person-pop" onMouseEnter={show} onMouseLeave={hide}><PersonCard person={p} /></span>}
    </span>
  )
}

type Found = { book: number; uri: string; etag: string; fn: string; email?: string; also?: string; phone?: string; org?: string; hasPhoto: boolean }
const cache = new Map<string, Promise<Person | null>>()

// lookupPerson finds a contact by email address in the person's address
// books (cached for the page's life); null when there is none.
export function lookupPerson(email: string): Promise<Person | null> {
  const key = email.trim().toLowerCase()
  if (!offered('contacts')) return Promise.resolve(null)
  if (!cache.has(key)) {
    cache.set(key, api<{ contacts: Found[] | null }>('GET', '/contacts?q=' + encodeURIComponent(key)).then((r) => {
      const c = (r.contacts ?? []).find((x) => x.email?.toLowerCase() === key) ?? r.contacts?.find((x) => x.also?.toLowerCase().split(' ').includes(key))
      return c ? personOf(c) : null
    }, () => {
      cache.delete(key)
      return null
    }))
  }
  return cache.get(key)!
}

// forgetPerson drops what lookupPerson remembers of an address (it was
// just saved as a contact), so the next lookup asks again.
export function forgetPerson(email: string) {
  cache.delete(email.trim().toLowerCase())
}

// personOf makes a Person of a contact summary.
export function personOf(c: Found): Person {
  const e = encodeURIComponent
  return {
    name: c.fn, email: c.email, phone: c.phone, org: c.org,
    photo: c.hasPhoto ? `/api/v1/contacts/${c.book}/${e(c.uri)}/photo?size=128&v=${e(c.etag)}` : undefined,
    contact: `/contacts/c/${c.book}/${e(c.uri)}`,
  }
}

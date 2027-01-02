// A person in mail (a sender, a recipient, a chip in the composer): their
// name as a button that opens their card. The card has the name, the
// address as text that can be selected, and what one does with a person
// in mail: Copy address, New message, Add to contacts (Open contact when
// they are one) and Search mail. In the composer (`brief`) it is the
// address and Copy address only: the other actions would leave the
// message being written.
//
// The card is a dialog of the browser's own (focus kept inside, Escape,
// focus back on the name): on a computer a small card at the name, on a
// phone a sheet from the bottom, by the shared dialog's styles
// (ui/sheet.css). The card of the suite (people/PersonCard.tsx) still
// shows when the pointer rests on a name in the reader.
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type MouseEvent } from 'react'
import { createPortal } from 'react-dom'
import { navigate } from '../../lib/router'
import { useBackCloses } from '../../lib/viewport'
import { forgetPerson, lookupPerson, PersonHover, type Person as Known } from '../../people/PersonCard'
import { Icon, type IconName } from '../../ui/icons'
import { IconButton } from '../../ui/ui'
import { displayName } from './core/address'
import { compose } from './core/composer'
import { saveContact } from './core/contacts'
import { handleError } from './core/state'
import { runSearch } from './core/store'
import { showSuccess } from './core/toast'
import type { EmailAddress } from './core/types'

/** A person's name; a click, Enter or Space opens their card. */
export function Person({ a, className, brief }: { a: EmailAddress, className?: string, brief?: boolean }) {
  const name = displayName(a)
  const [at, setAt] = useState<DOMRect | null>(null)
  // Counts the openings: the card under the pointer starts anew, closed.
  const [n, setN] = useState(0)
  const open = (e: MouseEvent<HTMLButtonElement>) => {
    e.stopPropagation()
    setN(n + 1)
    setAt(e.currentTarget.getBoundingClientRect())
  }
  // The focus goes back to the name when the card closes. The dialog
  // would see to it, but the name was drawn anew with the pointer's card
  // (the key below), and the one it remembers is gone.
  const ref = useRef<HTMLButtonElement>(null)
  const was = useRef(false)
  useEffect(() => {
    if (!at && was.current) ref.current?.focus()
    was.current = !!at
  }, [at])
  // The pointer's card is for the pointer: focus (the keyboard, or coming
  // back from the card) opens nothing.
  const button = <button ref={ref} type="button" className={`mail-person-name${className ? ` ${className}` : ''}`} aria-haspopup="dialog" onClick={open} onFocus={(e) => e.stopPropagation()}>{name}</button>
  return (
    <>
      {brief ? button : <PersonHover key={n} person={async () => (await lookupPerson(a.email)) ?? { name, email: a.email }}>{button}</PersonHover>}
      {at && <Card a={a} at={at} brief={brief} onClose={() => setAt(null)} />}
    </>
  )
}

function Card({ a, at, brief, onClose }: { a: EmailAddress, at: DOMRect, brief?: boolean, onClose: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  const name = displayName(a)
  // Their contact: undefined until asked, null when they are not one.
  const [contact, setContact] = useState<Known | null | undefined>(undefined)
  const [place, setPlace] = useState<CSSProperties>({})
  useBackCloses(true, onClose)
  useLayoutEffect(() => {
    const d = ref.current!
    // The phone's sheet styles, when the page has not got them yet: as
    // ui.tsx's Dialog asks for them (sheetStyles), by their mark.
    if (!getComputedStyle(document.documentElement).getPropertyValue('--sheet-in')) void import('../../ui/sheet.css')
    d.showModal()
    // Under the name, or above it where the window ends; inside the
    // window. A phone's sheet takes no notice (mail.css).
    const r = d.getBoundingClientRect()
    const top = at.bottom + 4 + r.height > innerHeight - 8 ? at.top - 4 - r.height : at.bottom + 4
    setPlace({ '--x': `${Math.max(8, Math.min(at.left, innerWidth - r.width - 8))}px`, '--y': `${Math.max(8, top)}px` } as CSSProperties)
    return () => d.close()
  }, [at])
  useEffect(() => {
    if (brief) return
    let gone = false
    void lookupPerson(a.email).then((p) => { if (!gone) setContact(p) })
    return () => { gone = true }
  }, [a.email, brief])

  const copy = () => {
    void navigator.clipboard?.writeText(a.email).then(() => showSuccess('Address copied'), () => undefined)
    onClose()
  }
  const add = async () => {
    try {
      await saveContact({ name: a.name ?? '', email: a.email })
      forgetPerson(a.email)
      setContact(await lookupPerson(a.email))
    } catch (e) {
      handleError(e)
    }
  }
  const act = (icon: IconName, label: string, run: () => void, off = false) => (
    <button type="button" disabled={off} onClick={run}><Icon name={icon} size={18} />{label}</button>
  )
  // On the body: inside a header or a chip it would take their type and
  // their clipping. A press beside the card closes it; Escape is the
  // dialog's own.
  return createPortal(
    <dialog ref={ref} className="dialog mail-person" data-surface="dialog" aria-label={name} style={place}
      onClick={(e) => { e.stopPropagation(); if (e.target === e.currentTarget) onClose() }}
      onClose={(e) => { if (e.target === e.currentTarget) onClose() }}>
      <header className="dialog-head">
        <h2>{name}</h2>
        <IconButton icon="x" label="Close" onClick={onClose} />
      </header>
      <div className="dialog-body">
        {name !== a.email && <span className="mail-person-addr">{a.email}</span>}
        <div className="mail-person-actions">
          {act('copy', 'Copy address', copy)}
          {!brief && act('mail', 'New message', () => { onClose(); void compose([{ name: a.name ?? null, email: a.email }]) })}
          {!brief && (contact
            ? act('contacts', 'Open contact', () => { onClose(); navigate(contact.contact!) })
            : act('userPlus', 'Add to contacts', () => void add(), contact === undefined))}
          {!brief && act('search', 'Search mail', () => { onClose(); void runSearch(a.email) })}
        </div>
      </div>
    </dialog>,
    document.body,
  )
}

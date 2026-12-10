// Pieces the Hearth Mail administration tabs share (Administration,
// Mailboxes; internal/mailadmin): a list of addresses edited as chips, an
// address's local part with its domain after it, quotas in GB, and the
// question before an editor with changes closes.
import { useId, useState, type KeyboardEvent } from 'react'
import type { Schemas } from '../../../api/client'
import { ask, Badge, Button } from '../../../ui/ui'

export type Overview = Schemas['HostedOverview']
export type Domain = Schemas['HostedDomain']
export type Contents = Schemas['HostedContents']
export type Mailbox = Schemas['HostedMailbox']
export type Group = Schemas['HostedGroup']
export type List = Schemas['HostedList']

/** Megabytes as the GB a quota field shows ("" for none). */
export const gbOf = (mb: number) => (mb ? String(Math.round((mb / 1024) * 10) / 10) : '')
/** What a quota field holds, as megabytes (0 for none). */
export const mbOf = (gb: string) => Math.max(0, Math.round(Number(gb) * 1024) || 0)

/**
 * A size in the units people read (12 MB, 1.5 GB). Kept here rather than
 * imported from Mail's helpers: that import tied this chunk to Mail's and
 * grew the first page's list of chunks to fetch.
 */
function size(bytes: number) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let v = bytes
  let u = 0
  while (v >= 1024 && u < units.length - 1) {
    v /= 1024
    u++
  }
  return u === 0 ? `${v} B` : `${v < 10 ? v.toFixed(1) : Math.round(v)} ${units[u]}`
}

/** Use and quota in one phrase: "12 MB of 2 GB", or the use alone. */
export function usage(usedBytes: number, quotaMb: number) {
  return quotaMb ? `${size(usedBytes)} of ${size(quotaMb * 1024 * 1024)}` : size(usedBytes)
}

/** A guard for an editor's Dialog: closes at once unless something changed. */
export function guardFor(changed: boolean) {
  return () => (changed ? ask('Discard your changes?', 'Discard') : true as const)
}

/** The addresses typed into a field: split on commas, semicolons and spaces. */
export function splitAddresses(text: string) {
  return text.split(/[\s,;]+/).map((s) => s.trim().toLowerCase()).filter(Boolean)
}

/**
 * AddressChips edits a list of addresses: each one a chip with a remove
 * button, and a field that adds what is typed on Enter, a comma or Add
 * (several at once when pasted). suggestions fill the field's list.
 */
export function AddressChips({ label, value, onChange, placeholder, suggestions }: {
  label: string; value: string[]; onChange: (v: string[]) => void; placeholder?: string; suggestions?: string[]
}) {
  const id = useId()
  const [text, setText] = useState('')
  const add = () => {
    const more = splitAddresses(text).filter((a) => !value.includes(a))
    if (more.length) onChange([...value, ...more])
    setText('')
  }
  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter' || e.key === ',') {
      e.preventDefault()
      add()
    }
  }
  return (
    <div className="field mailadm-chips">
      <label htmlFor={id}>{label}</label>
      {value.length > 0 && (
        <span className="chips">
          {value.map((a) => (
            <span key={a} className="chip">{a}<button type="button" aria-label={`Remove ${a}`} onClick={() => onChange(value.filter((x) => x !== a))}>×</button></span>
          ))}
        </span>
      )}
      <div className="mailadm-add">
        <input id={id} type="text" inputMode="email" autoCapitalize="none" spellCheck={false} placeholder={placeholder} value={text}
          list={suggestions?.length ? `${id}-list` : undefined} onChange={(e) => setText(e.target.value)} onKeyDown={onKey} onBlur={() => { if (text.trim()) add() }} />
        <Button type="button" onClick={add} disabled={!text.trim()}>Add</Button>
      </div>
      {suggestions?.length ? <datalist id={`${id}-list`}>{suggestions.map((s) => <option key={s} value={s} />)}</datalist> : null}
    </div>
  )
}

/** AddressField is an address's local part with its domain shown after it. */
export function AddressField({ domain, value, onChange }: { domain: string; value: string; onChange: (v: string) => void }) {
  const id = useId()
  return (
    <div className="field">
      <label htmlFor={id}>Address</label>
      <div className="mailadm-address">
        <input id={id} required maxLength={64} autoCapitalize="none" autoComplete="off" spellCheck={false} value={value}
          onChange={(e) => onChange(e.target.value.toLowerCase())} autoFocus />
        <span className="muted">@{domain}</span>
      </div>
    </div>
  )
}

/**
 * The badge for a mailbox Hearth itself relies on (a member's carries
 * the person's name), or for one that has no Hearth account (notLinked).
 */
export function HearthBadge({ use, notLinked }: { use: Mailbox['hearth']; notLinked?: boolean }) {
  if (!use) return notLinked ? <Badge>No Hearth account</Badge> : null
  if (use.kind === 'kept') return <Badge tone="warn">Kept</Badge>
  return <Badge tone="accent">{use.kind === 'key' ? 'Hearth' : use.person || 'Member'}</Badge>
}

/** How many of these mailboxes have no Hearth account, as the sentence above the list says it. */
export function unownedSentence(n: number) {
  return n === 1 ? '1 mailbox on the mail server has no Hearth account' : `${n} mailboxes on the mail server have no Hearth account`
}

/** The aliases' addresses, for an editor. */
export const aliasAddresses = (list: { address: string }[] | null | undefined) => (list ?? []).map((a) => a.address)

/** Whether two lists hold the same items in the same order. */
export const same = (a: string[], b: string[]) => a.length === b.length && a.every((x, i) => x === b[i])

// The contact editor: names, phones, emails, addresses, websites,
// birthday, organisation, notes, groups and the photo. Only the fields
// shown here are changed on the card; whatever else a phone or another
// app keeps on it stays. Leaving with changes not saved (Cancel, the back
// gesture) asks first (ui/leave.ts).
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { ApiError } from '../../api/client'
import { Icon } from '../../ui/icons'
import { useLeaveGuard } from '../../ui/leave'
import { EditorBar } from '../../ui/editorbar'
import { NoAccess } from '../../shell/noaccess'
import { Button, ErrorText, Field, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { type Collection } from '../pim/collections'
import { capi, contactPath, mailTypes, phoneTypes, typeLabel, type Address, type Contact, type GroupCount, type Ref, type Typed } from './capi'
import { Photo } from './Contacts'
import '../../ui/shared.css'

const empty: Contact = {
  book: 0, uri: '', etag: '', uid: '', version: '4.0', fn: '', name: {}, phones: [], emails: [], urls: [], addresses: [], groups: [], hasPhoto: false,
} as unknown as Contact

export function Editor({ ref_, books, groups, defaultBook, presetGroup, onSaved }: {
  ref_: Ref | null; books: Collection[]; groups: GroupCount[]; defaultBook?: number; presetGroup?: string; onSaved: () => void
}) {
  const [c, setC] = useState<Contact | null>(ref_ ? null : { ...empty, groups: presetGroup ? [presetGroup] : [] })
  // The one chosen; until then the first, which may come after the form.
  const [chosen, setBook] = useState<number>()
  const book = chosen ?? defaultBook
  const [more, setMore] = useState(false)
  const [photo, setPhoto] = useState<File | null>(null)
  const [photoURL, setPhotoURL] = useState('')
  const [loadErr, setLoadErr] = useState<unknown>(null)
  // autoFn: the shown name follows the name fields (it was made from them,
  // or the contact is new); a name typed in by hand stays.
  const [autoFn, setAutoFn] = useState(true)
  const fileRef = useRef<HTMLInputElement>(null)
  // The contact as it opened (or as last saved in place), to tell whether
  // leaving loses anything.
  const opened = useRef<Contact | null>(null)
  if (c && !opened.current) opened.current = c
  const dirty = !!photo || (!!c && c !== opened.current && JSON.stringify(c) !== JSON.stringify(opened.current))
  const leave = useLeaveGuard(dirty, ref_ ? contactPath(ref_) : '/contacts', 'Discard your changes to this contact?')

  useEffect(() => {
    if (!ref_) return
    capi.get(ref_).then((x) => {
      setC(x)
      setAutoFn(x.fn === composed(x))
      setMore(!!(x.name?.prefix || x.name?.additional || x.name?.suffix || x.nickname))
    }, setLoadErr)
  }, [ref_?.book, ref_?.uri]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!photo) return
    const u = URL.createObjectURL(photo)
    setPhotoURL(u)
    return () => URL.revokeObjectURL(u)
  }, [photo])

  const save = useAction(async () => {
    if (!c) return
    let saved: Contact
    if (ref_) saved = await capi.update(ref_, c.etag, c)
    else {
      if (!book) throw new ApiError(422, 'book', 'Choose an address book')
      saved = await capi.create(book, c)
    }
    if (photo) {
      try {
        saved = await capi.setPhoto(saved, photo)
      } catch (e) {
        toast(e instanceof ApiError ? `Saved, but the photo: ${e.message}` : 'Saved, but the photo could not be stored')
      }
    }
    onSaved()
    leave.go(contactPath(saved))
  })
  const removePhoto = useAction(async () => {
    if (!ref_ || !c) return
    const saved = await capi.removePhoto(ref_)
    // The new version mark goes with what this form opened with. Changed
    // elsewhere since, the old one stays, and Save says so.
    const rest = (x: Contact | null) => JSON.stringify({ ...x, hasPhoto: false, etag: '', updated: '' })
    const gone = { hasPhoto: false, etag: rest(saved) === rest(opened.current) ? saved.etag : c.etag }
    if (opened.current) opened.current = { ...opened.current, ...gone }
    setC((now) => now && { ...now, ...gone }) // with what was typed meanwhile
    onSaved()
  })

  if (loadErr) return <div className="ceditor"><NoAccess what="contact" error={loadErr} /></div>
  if (!c) return <div className="ceditor"><Loading /></div>
  const set = (patch: Partial<Contact>) => setC({ ...c, ...patch })
  const setName = (k: keyof NonNullable<Contact['name']>, v: string) => set({ name: { ...c.name, [k]: v }, ...(autoFn ? { fn: '' } : {}) })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    void save.run()
  }
  const cancel = () => void leave.cancel()
  const writable = books.filter((b) => b.writable)
  const hasName = !!(c.name?.given || c.name?.family || c.fn || c.org || (c.emails ?? []).some((x) => x.value) || (c.phones ?? []).some((x) => x.value))

  return (
    <form className="ceditor" onSubmit={submit} aria-label={ref_ ? `Edit ${c.fn}` : 'New contact'}>
      <EditorBar lead={<IconButton type="button" icon="x" label="Cancel" onClick={cancel} />} title={ref_ ? 'Edit contact' : 'New contact'}>
        <Button kind="primary" type="submit" busy={save.busy} disabled={!hasName}>Save</Button>
      </EditorBar>
      <ErrorText error={save.error} />

      <div className="cphoto-edit">
        {photoURL ? <img className="cphoto" src={photoURL} alt="" width={96} height={96} />
          : ref_ && c.hasPhoto ? <Photo c={c} size={96} />
          : <span className="cphoto-none"><Icon name="camera" size={28} /></span>}
        <div className="cphoto-actions">
          <Button type="button" icon="camera" onClick={() => fileRef.current?.click()}>{c.hasPhoto || photo ? 'Change photo' : 'Add photo'}</Button>
          {ref_ && c.hasPhoto && !photo && <Button type="button" kind="ghost" busy={removePhoto.busy} onClick={() => void removePhoto.run()}>Remove</Button>}
          {photo && <Button type="button" kind="ghost" onClick={() => { setPhoto(null); setPhotoURL('') }}>{c.hasPhoto ? 'Keep the old one' : 'Remove'}</Button>}
        </div>
        <input ref={fileRef} type="file" accept="image/*" hidden aria-label="Choose a photo" onChange={(e) => setPhoto(e.target.files?.[0] ?? null)} />
      </div>

      <Section title="Name">
        <div className="grid2">
          <Field label="First name" value={c.name?.given ?? ''} onChange={(e) => setName('given', e.target.value)} autoFocus={!ref_} />
          <Field label="Last name" value={c.name?.family ?? ''} onChange={(e) => setName('family', e.target.value)} />
          {more && <>
            <Field label="Title (Dr, Ms…)" value={c.name?.prefix ?? ''} onChange={(e) => setName('prefix', e.target.value)} />
            <Field label="Middle name" value={c.name?.additional ?? ''} onChange={(e) => setName('additional', e.target.value)} />
            <Field label="Suffix (Jr, PhD…)" value={c.name?.suffix ?? ''} onChange={(e) => setName('suffix', e.target.value)} />
            <Field label="Nickname" value={c.nickname ?? ''} onChange={(e) => set({ nickname: e.target.value })} />
          </>}
        </div>
        {!more && <button type="button" className="link-btn" onClick={() => setMore(true)}>More name fields</button>}
        <Field label="Shown as" placeholder="Made from the name when empty" value={autoFn ? '' : c.fn ?? ''} onChange={(e) => { setAutoFn(e.target.value === ''); set({ fn: e.target.value }) }} />
      </Section>

      <Section title="Work">
        <div className="grid2">
          <Field label="Organisation" value={c.org ?? ''} onChange={(e) => set({ org: e.target.value })} />
          <Field label="Department" value={c.department ?? ''} onChange={(e) => set({ department: e.target.value })} />
          <Field label="Job title" value={c.title ?? ''} onChange={(e) => set({ title: e.target.value })} />
        </div>
      </Section>

      <Section title="Phone">
        <TypedList items={c.phones ?? []} types={phoneTypes} kind="tel" label="Phone" onChange={(phones) => set({ phones })} />
      </Section>
      <Section title="Email">
        <TypedList items={c.emails ?? []} types={mailTypes} kind="email" label="Email" onChange={(emails) => set({ emails })} />
      </Section>
      <Section title="Address">
        <Addresses items={c.addresses ?? []} onChange={(addresses) => set({ addresses })} />
      </Section>
      <Section title="Website">
        <TypedList items={c.urls ?? []} types={['home', 'work', 'other']} kind="url" label="Website" onChange={(urls) => set({ urls })} />
      </Section>

      <Section title="More">
        <Birthday value={c.birthday ?? ''} onChange={(birthday) => set({ birthday })} />
        <div className="field">
          <label htmlFor="c-note">Notes</label>
          <textarea id="c-note" rows={4} value={c.note ?? ''} onChange={(e) => set({ note: e.target.value })} />
        </div>
        <GroupsField value={c.groups ?? []} known={groups.map((g) => g.name)} onChange={(g) => set({ groups: g })} />
        {!ref_ && (
          <div className="field">
            <label htmlFor="c-book">Address book</label>
            <select id="c-book" value={book ?? ''} onChange={(e) => setBook(Number(e.target.value))}>
              {writable.map((b) => <option key={b.id} value={b.id}>{b.name}</option>)}
            </select>
          </div>
        )}
      </Section>
      <div className="actions ceditor-foot">
        <Button type="button" onClick={cancel}>Cancel</Button>
        <Button kind="primary" type="submit" busy={save.busy} disabled={!hasName}>Save</Button>
      </div>
    </form>
  )
}

// composed is the name the server makes from the name fields.
function composed(c: Contact): string {
  const n = c.name ?? {}
  return [n.prefix, n.given, n.additional, n.family, n.suffix].filter((x) => x && x.trim()).join(' ')
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return <fieldset className="csection"><legend>{title}</legend>{children}</fieldset>
}

// TypedList edits phones, emails or websites: a kind and a value each.
function TypedList({ items, types, kind, label, onChange }: { items: Typed[]; types: string[]; kind: 'tel' | 'email' | 'url'; label: string; onChange: (x: Typed[]) => void }) {
  const set = (i: number, patch: Partial<Typed>) => onChange(items.map((x, j) => (j === i ? { ...x, ...patch } : x)))
  return (
    <div className="typed">
      {items.map((x, i) => (
        <div className="typed-row" key={i}>
          <select aria-label={`${label} ${i + 1} kind`} value={x.type} onChange={(e) => set(i, { type: e.target.value })}>
            {(types.includes(x.type) ? types : [...types, x.type]).map((t) => <option key={t} value={t}>{typeLabel[t] ?? t}</option>)}
          </select>
          {/* A website as people write it, www.example.org, is fine: no url field, which refuses it. */}
          <input type={kind === 'url' ? 'text' : kind} aria-label={`${label} ${i + 1}`} value={x.value} onChange={(e) => set(i, { value: e.target.value })} inputMode={kind === 'email' ? undefined : kind} autoCapitalize={kind === 'url' ? 'none' : undefined} />
          <IconButton type="button" icon="x" label={`Remove ${label.toLowerCase()} ${i + 1}`} onClick={() => onChange(items.filter((_, j) => j !== i))} />
        </div>
      ))}
      <button type="button" className="link-btn" onClick={() => onChange([...items, { type: types[0], value: '' }])}><Icon name="plus" size={16} />Add {label.toLowerCase()}</button>
    </div>
  )
}

function Addresses({ items, onChange }: { items: Address[]; onChange: (x: Address[]) => void }) {
  const set = (i: number, patch: Partial<Address>) => onChange(items.map((x, j) => (j === i ? { ...x, ...patch } : x)))
  return (
    <div className="typed">
      {items.map((a, i) => (
        <div className="addr" key={i}>
          <div className="typed-row">
            <select aria-label={`Address ${i + 1} kind`} value={a.type} onChange={(e) => set(i, { type: e.target.value })}>
              {['home', 'work', 'other'].map((t) => <option key={t} value={t}>{typeLabel[t]}</option>)}
            </select>
            <span className="grow" />
            <IconButton type="button" icon="x" label={`Remove address ${i + 1}`} onClick={() => onChange(items.filter((_, j) => j !== i))} />
          </div>
          <Field label="Street" value={a.street ?? ''} onChange={(e) => set(i, { street: e.target.value })} />
          <div className="grid2">
            <Field label="Postal code" value={a.postalCode ?? ''} onChange={(e) => set(i, { postalCode: e.target.value })} />
            <Field label="City" value={a.locality ?? ''} onChange={(e) => set(i, { locality: e.target.value })} />
            <Field label="Region" value={a.region ?? ''} onChange={(e) => set(i, { region: e.target.value })} />
            <Field label="Country" value={a.country ?? ''} onChange={(e) => set(i, { country: e.target.value })} />
          </div>
        </div>
      ))}
      <button type="button" className="link-btn" onClick={() => onChange([...items, { type: 'home' } as Address])}><Icon name="plus" size={16} />Add address</button>
    </div>
  )
}

// Birthday: a date, or a day and month when the year is not known.
function Birthday({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const noYear = value.startsWith('--')
  const date = noYear ? `2000-${value.slice(2)}` : value
  return (
    <div className="field">
      <label htmlFor="c-bday">Birthday</label>
      <div className="bday">
        <input id="c-bday" type="date" value={date} onChange={(e) => onChange(e.target.value ? (noYear ? '--' + e.target.value.slice(5) : e.target.value) : '')} />
        <label className="inline"><input type="checkbox" checked={noYear} disabled={!value} onChange={(e) => onChange(e.target.checked ? '--' + date.slice(5) : date)} />Year not known</label>
      </div>
    </div>
  )
}

function GroupsField({ value, known, onChange }: { value: string[]; known: string[]; onChange: (v: string[]) => void }) {
  const [text, setText] = useState('')
  const add = () => {
    const g = text.trim()
    if (g && !value.some((x) => x.toLowerCase() === g.toLowerCase())) onChange([...value, g])
    setText('')
  }
  return (
    <div className="field">
      <label htmlFor="c-groups">Groups</label>
      <div className="chips">
        {value.map((g) => <span key={g} className="chip">{g}<button type="button" aria-label={`Remove from ${g}`} onClick={() => onChange(value.filter((x) => x !== g))}><Icon name="x" size={14} /></button></span>)}
      </div>
      <div className="cgroup-add">
        <input id="c-groups" list="editor-groups" placeholder="Add to a group" value={text} onChange={(e) => setText(e.target.value)} onBlur={add}
          onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); add() } }} maxLength={200} />
        <datalist id="editor-groups">{known.filter((k) => !value.includes(k)).map((g) => <option key={g} value={g} />)}</datalist>
        <Button type="button" onClick={add} disabled={!text.trim()}>Add</Button>
      </div>
    </div>
  )
}

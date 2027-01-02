// One contact, read-only: how to reach them, with actions (edit, groups,
// download, copy or move to another address book, delete).
import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { on } from '../../lib/events'
import { goBack, Link, navigate } from '../../lib/router'
import { useSeen } from '../../lib/seen'
import { Icon, type IconName } from '../../ui/icons'
import { EditorBar } from '../../ui/editorbar'
import { NoAccess } from '../../shell/noaccess'
import { Button, Dialog, ErrorText, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { Dot, type Collection } from '../pim/collections'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { addressLines, birthdayText, capi, contactPath, exportURL, typeLabel, type Contact, type GroupCount, type Ref } from './capi'
import { Photo } from './Contacts'
import { PersonActions } from '../../people/PersonCard'
import '../../ui/shared.css'

export function Details({ ref_, books, groups, onDelete, onChanged }: {
  ref_: Ref; books: Collection[]; groups: GroupCount[]
  onDelete: (c: Ref & { fn: string; etag: string }) => void; onChanged: () => void
}) {
  const [c, setC] = useSeen<Contact | null>(`contact:${ref_.book}/${ref_.uri}`, null)
  const [error, setError] = useState<unknown>(null)
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const [picking, setPicking] = useState<null | 'copy' | 'move'>(null)
  const [adding, setAdding] = useState('')
  // One change of the groups at a time: each needs the version before it.
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    let live = true
    const load = () => capi.get(ref_).then((x) => live && (setC(x), setError(null)), (e) => live && setError(e))
    void load()
    // Changed elsewhere (another tab, a phone): show the new version.
    const off = on('pim.object', (d) => d.collection === ref_.book && d.uri === ref_.uri && (d.deleted ? navigate('/contacts', true) : void load()))
    return () => {
      live = false
      off()
    }
  }, [ref_.book, ref_.uri]) // eslint-disable-line react-hooks/exhaustive-deps

  if (error) return <div className="cdetails"><Back /><NoAccess what="contact" error={error} /></div>
  if (!c) return <div className="cdetails"><Loading /></div>
  const book = books.find((b) => b.id === c.book)
  const writable = !!book?.writable

  // Group changes show at once and are undone if the server refuses.
  const setGroups = async (next: string[]) => {
    const before = c
    setSaving(true)
    setC({ ...c, groups: next })
    try {
      const saved = await capi.update(ref_, c.etag, { ...c, groups: next })
      setC(saved)
      onChanged()
    } catch (e) {
      setC(before)
      toast(e instanceof ApiError ? e.message : 'Could not change the groups')
    } finally {
      setSaving(false)
    }
  }

  const actions: MenuAction[] = [
    { label: 'Download vCard', icon: 'download', run: () => location.assign(exportURL(c.book, c.uri)) },
    { label: 'Copy to…', icon: 'copy', run: () => setPicking('copy'), hidden: books.filter((b) => b.writable && b.id !== c.book).length === 0 },
    { label: 'Move to…', icon: 'move', run: () => setPicking('move'), hidden: !writable || books.filter((b) => b.writable && b.id !== c.book).length === 0 },
    'sep',
    { label: 'Delete', icon: 'trash', danger: true, run: () => onDelete({ book: c.book, uri: c.uri, fn: c.fn, etag: c.etag }), hidden: !writable },
  ]
  const known = groups.map((g) => g.name).filter((g) => !(c.groups ?? []).some((x) => x.toLowerCase() === g.toLowerCase()))

  return (
    <article className="cdetails" aria-label={c.fn}>
      <EditorBar lead={<Back />}>
        {writable && <Button icon="pencil" onClick={() => navigate(contactPath(c) + '/edit')}>Edit</Button>}
        <IconButton icon="more" label="More actions" onClick={(e) => setMenu({ x: e.clientX, y: e.clientY })} />
      </EditorBar>
      <header className="cdetails-head">
        <Photo c={c} size={96} />
        <div>
          <h1>{c.fn}</h1>
          {(c.title || c.org || c.department) && <p className="muted">{[c.title, [c.org, c.department].filter(Boolean).join(', ')].filter(Boolean).join(' · ')}</p>}
          {c.nickname && <p className="muted">“{c.nickname}”</p>}
          <PersonActions person={{ name: c.fn, email: c.emails?.[0]?.value, phone: c.phones?.[0]?.value }} />
          {book && <p className="cbook"><Dot color={book.color} />{book.name}</p>}
        </div>
      </header>

      <div className="cfacts">
        {(c.phones ?? []).map((p, i) => <Fact key={'p' + i} icon="phone" label={typeLabel[p.type] ?? p.type} href={`tel:${p.value.replace(/[^\d+]/g, '')}`} value={p.value} />)}
        {(c.emails ?? []).map((m, i) => <Fact key={'m' + i} icon="mail" label={typeLabel[m.type] ?? m.type} href={`mailto:${m.value}`} value={m.value} />)}
        {(c.addresses ?? []).map((a, i) => (
          <Fact key={'a' + i} icon="pin" label={typeLabel[a.type] ?? a.type} value={addressLines(a).join('\n')}
            href={`https://www.openstreetmap.org/search?query=${encodeURIComponent(addressLines(a).join(', '))}`} />
        ))}
        {(c.urls ?? []).map((u, i) => <Fact key={'u' + i} icon="link" label="Website" href={/^https?:\/\//i.test(u.value) ? u.value : `https://${u.value}`} value={u.value} />)}
        {c.birthday && <Fact icon="gift" label="Birthday" value={birthdayText(c.birthday)} />}
        {c.note && <Fact icon="doc" label="Notes" value={c.note} />}
        {(c.phones ?? []).length + (c.emails ?? []).length + (c.addresses ?? []).length + (c.urls ?? []).length === 0 && !c.birthday && !c.note && (
          <p className="muted">Nothing else is known about {c.fn}.{writable && <> <Link href={contactPath(c) + '/edit'}>Add details</Link></>}</p>
        )}
      </div>

      <section className="cgroups" aria-label="Groups">
        <h2>Groups</h2>
        <div className="chips">
          {(c.groups ?? []).map((g) => (
            <span key={g} className="chip">{g}{writable && <button aria-label={`Remove from ${g}`} disabled={saving} onClick={() => void setGroups((c.groups ?? []).filter((x) => x !== g))}><Icon name="x" size={14} /></button>}</span>
          ))}
          {(c.groups ?? []).length === 0 && <span className="muted">In no group</span>}
        </div>
        {writable && (
          <form className="cgroup-add" onSubmit={(e) => {
            e.preventDefault()
            const g = adding.trim()
            if (g && !(c.groups ?? []).some((x) => x.toLowerCase() === g.toLowerCase())) void setGroups([...(c.groups ?? []), g])
            setAdding('')
          }}>
            <input list="known-groups" placeholder="Add to a group" aria-label="Add to a group" value={adding} onChange={(e) => setAdding(e.target.value)} maxLength={200} />
            <datalist id="known-groups">{known.map((g) => <option key={g} value={g} />)}</datalist>
            <Button type="submit" disabled={!adding.trim() || saving}>Add</Button>
          </form>
        )}
      </section>

      {menu && <RowMenu at={menu} actions={actions} close={() => setMenu(null)} />}
      <BookPicker open={picking !== null} move={picking === 'move'} books={books.filter((b) => b.writable && b.id !== c.book)} onClose={() => setPicking(null)}
        onPick={async (to) => {
          const n = await capi.copy(c, to, picking === 'move')
          onChanged()
          toast(picking === 'move' ? `Moved ${c.fn}` : `Copied ${c.fn}`)
          if (picking === 'move') navigate(contactPath(n), true)
        }} />
    </article>
  )
}

function Back() {
  return <span className="only-phone"><IconButton icon="back" label="Back to the list" onClick={() => goBack('/contacts')} /></span>
}

function Fact({ icon, label, value, href }: { icon: IconName; label: string; value: string; href?: string }) {
  return (
    <div className="cfact">
      <Icon name={icon} size={18} />
      <div>
        <div className="cfact-label">{label}</div>
        {href ? <a href={href} target={href.startsWith('http') ? '_blank' : undefined} rel="noreferrer noopener" className="cfact-value">{value}</a>
          : <div className="cfact-value">{value}</div>}
      </div>
    </div>
  )
}

function BookPicker({ open, move, books, onClose, onPick }: { open: boolean; move: boolean; books: Collection[]; onClose: () => void; onPick: (id: number) => Promise<void> }) {
  const act = useAction(async (id: number) => {
    await onPick(id)
    onClose()
  })
  return (
    <Dialog open={open} title={move ? 'Move to' : 'Copy to'} onClose={onClose}>
      <div className="picker">
        {books.map((b) => <button key={b.id} disabled={act.busy} onClick={() => void act.run(b.id)}><Dot color={b.color} />{b.name}</button>)}
      </div>
      <ErrorText error={act.error} />
    </Dialog>
  )
}

// Administration, Mailboxes, the Mailboxes tab: a domain's user mailboxes
// on Hearth Mail (address, name, use and quota, aliases), a new one, and
// each one's name, quota, aliases, address (renamed, the old one stays
// as an alias), password and deletion. A member's mailbox carries the
// person's name from Hearth, and a quota set here is that person's own;
// when their name changed, the address the pattern now gives is offered.
// A mailbox
// Hearth itself relies on (a member's own, a deleted member's kept one,
// the account of Hearth's key) keeps its password and is not deleted
// here: the server refuses it, and the page does not offer it.
// Whose a mailbox is in Hearth is set here too (Hearth account): assigned
// to a person, moved to another, or left without one; a person may have
// several, and no password of the mailbox is asked. Those without a
// Hearth account are counted in a sentence above the list, each with
// Assign. A mailbox's mail may be forwarded, with a copy kept or not, and
// what was deleted in it put back (DeletedMail.tsx).
import { useEffect, useState, type FormEvent } from 'react'
import { api } from '../../../api/client'
import { useData } from '../../../lib/data'
import { usePhone } from '../../../lib/media'
import { ask, Avatar, Badge, Button, Dialog, Empty, ErrorText, Field, Switch, toast, useAction } from '../../../ui/ui'
import { PasswordField } from '../../../ui/rarer'
import { allUsers } from '../allUsers'
import { DeletedMail } from './DeletedMail'
import { AddressChips, AddressField, aliasAddresses, gbOf, guardFor, HearthBadge, mbOf, same, unownedSentence, usage, type Domain, type Mailbox } from './parts'

/** A person a mailbox may be assigned to. */
type Person = { id: number; name: string }

/** What assigning a mailbox came to (mailprov.Assignment). */
type Assignment = { address: string; person: string; from?: string; connected: boolean; note?: string }

/** The people who may own a mailbox: members, not guests, not disabled. */
function usePeople() {
  const { data, error } = useData(allUsers)
  return { error, people: (data ?? []).filter((u) => u.kind === 'user' && !u.disabled)
    .map((u): Person => ({ id: u.id, name: u.displayName ? `${u.displayName} (${u.username})` : u.username })) }
}

/** Give a mailbox to a person and say what came of it. */
async function assign(id: string, userId: number) {
  const got = await api<Assignment>('PUT', `/admin/mail/mailboxes/${id}/owner`, { userId })
  toast(got.connected ? (got.from ? 'Moved' : 'Assigned') : got.note || 'Assigned')
}

export function MailboxList({ domain, list, unowned, canForward, reload, creating, onCreated }: {
  domain: Domain; list: Mailbox[]; unowned: number; canForward: boolean; reload: () => Promise<void>; creating: boolean; onCreated: () => void
}) {
  const [open, setOpen] = useState<Mailbox | null>(null)
  const { people, error } = usePeople()
  return (
    <>
      {/* Without them a mailbox can be given to nobody. */}
      <ErrorText error={error} />
      {unowned > 0 && <p className="mailadm-unowned">{unownedSentence(unowned)}</p>}
      {list.length === 0 ? <Empty icon="mail" text="No mailboxes" /> : (
        <ul className="list">
          {list.map((m) => (
            <li key={m.id}>
              <button className="list-main" onClick={() => setOpen(m)}>
                <Avatar name={m.name || m.address} />
                <span className="list-text">
                  <span className="list-title">{m.address}</span>
                  <span className="muted">{[m.name, usage(m.usedBytes, m.quotaMb), m.aliases?.length ? `${m.aliases.length} ${m.aliases.length === 1 ? 'alias' : 'aliases'}` : ''].filter(Boolean).join(' · ')}</span>
                </span>
              </button>
              <span className="badges">{m.forward && <Badge>Forwarded</Badge>}<HearthBadge use={m.hearth} notLinked={m.notLinked} /></span>
              {m.notLinked && <Button onClick={() => setOpen(m)}>Assign</Button>}
            </li>
          ))}
        </ul>
      )}
      <NewMailbox domain={domain} people={people} open={creating} onClose={onCreated} onMade={reload} />
      {open && <MailboxDialog key={open.id} box={open} canForward={canForward} people={people} onClose={() => setOpen(null)} onChanged={reload} />}
    </>
  )
}

// PersonSelect is the choice of the person a mailbox belongs to; none:
// the mailbox has no Hearth account.
function PersonSelect({ id, people, value, onChange }: { id: string; people: Person[]; value: string; onChange: (v: string) => void }) {
  return (
    <div className="field">
      <label htmlFor={id}>Hearth account</label>
      <select id={id} value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="">None</option>
        {people.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
      </select>
    </div>
  )
}

// NewMailbox makes a user mailbox on the domain: its address, name,
// password and quota, and whose it is in Hearth.
function NewMailbox({ domain, people, open, onClose, onMade }: { domain: Domain; people: Person[]; open: boolean; onClose: () => void; onMade: () => Promise<void> }) {
  const blank = { name: '', fullName: '', password: '', quota: '', owner: '' }
  const [f, setF] = useState(blank)
  const phone = usePhone()
  useEffect(() => { if (open) setF(blank) }, [open])
  const make = useAction(async (e: FormEvent) => {
    e.preventDefault()
    const made = await api<Mailbox>('POST', `/admin/mail/domains/${domain.id}/mailboxes`, { name: f.name, fullName: f.fullName, password: f.password, quotaMb: mbOf(f.quota) })
    // Made first, then given to its person: a refused assignment leaves
    // the mailbox there, without a Hearth account, to assign again.
    try {
      if (f.owner) await assign(made.id, Number(f.owner))
      else toast('Mailbox made')
    } finally {
      await onMade()
    }
    onClose()
  })
  const changed = f.name !== '' || f.fullName !== '' || f.password !== ''
  return (
    <Dialog open={open} title="New mailbox" onClose={() => { make.setError(null); onClose() }} page="close" guard={guardFor(changed)}
      action={<Button kind="primary" type="submit" form="mailadm-new-mailbox" busy={make.busy}>Make</Button>}>
      {open && (
        <form id="mailadm-new-mailbox" className="stack" onSubmit={(e) => void make.run(e)}>
          <AddressField domain={domain.name} value={f.name} onChange={(name) => setF({ ...f, name })} />
          <Field label="Name" maxLength={128} value={f.fullName} onChange={(e) => setF({ ...f, fullName: e.target.value })} />
          <PasswordField label="Password" required minLength={8} maxLength={256} autoComplete="new-password" value={f.password}
            onChange={(e) => setF({ ...f, password: e.target.value })} />
          <Field label="Quota (GB)" type="number" inputMode="decimal" min={0} step="any" placeholder="Server's own" value={f.quota}
            onChange={(e) => setF({ ...f, quota: e.target.value })} />
          <PersonSelect id="mailadm-new-owner" people={people} value={f.owner} onChange={(owner) => setF({ ...f, owner })} />
          <ErrorText error={make.error} />
          {/* On a phone Make is in the bar on top. */}
          {!phone && <div className="actions"><Button kind="primary" type="submit" busy={make.busy}>Make</Button></div>}
        </form>
      )}
    </Dialog>
  )
}

// MailboxDialog is one mailbox: its name, quota and aliases saved
// together, its address renamed, a new password, and Delete.
function MailboxDialog({ box, canForward, people, onClose, onChanged }: { box: Mailbox; canForward: boolean; people: Person[]; onClose: () => void; onChanged: () => Promise<void> }) {
  const start = { fullName: box.name, quota: gbOf(box.quotaMb), aliases: aliasAddresses(box.aliases) }
  const [f, setF] = useState(start)
  const [password, setPassword] = useState('')
  const [deleted, setDeleted] = useState(false)
  const at = box.address.indexOf('@')
  const local = box.address.slice(0, at)
  // The address offered when the person's name changed, else its own.
  const [name, setName] = useState(box.hearth?.renameTo || local)
  const phone = usePhone()
  const act = useAction(async (fn: () => Promise<void>) => fn())
  // Whose it is in Hearth: the person Hearth records, or none.
  const ownerNow = box.hearth?.userId ? String(box.hearth.userId) : ''
  const [owner, setOwner] = useState(ownerNow)
  // Its person may be a guest or disabled: still shown, to unassign.
  const choices = !ownerNow || people.some((p) => String(p.id) === ownerNow) ? people
    : [{ id: Number(ownerNow), name: box.hearth?.person || box.address }, ...people]
  // A member's own mailbox carries their name; one assigned to them keeps its own.
  const member = box.hearth?.kind === 'member' && !box.hearth.assigned
  const fixed = box.hearth?.kind === 'key' || box.hearth?.kind === 'kept'
  const changed = f.fullName !== start.fullName || f.quota !== start.quota || !same(f.aliases, start.aliases) || password !== ''
  const save = (e?: FormEvent) => {
    e?.preventDefault()
    void act.run(async () => {
      // A quota left as it was is sent as it is, not as the rounded GB
      // the field shows (100 MB reads 0.1 GB, which is 102 MB).
      const quotaMb = f.quota === start.quota ? box.quotaMb : mbOf(f.quota)
      await api('PUT', `/admin/mail/mailboxes/${box.id}`, { fullName: f.fullName, quotaMb, aliases: f.aliases })
      await onChanged()
      toast('Saved')
      onClose()
    })
  }
  const domain = box.address.slice(at + 1)
  return (
    <Dialog open title={box.address} onClose={onClose} page="close" guard={guardFor(changed)}
      action={<Button kind="primary" type="submit" form="mailadm-mailbox" busy={act.busy}>Save</Button>}>
      <div className="stack">
        {box.hearth && (
          <div className="sso-status">
            <HearthBadge use={box.hearth} />
            {box.hearth.keptUntil && <span className="muted">{`Until ${new Date(box.hearth.keptUntil).toLocaleDateString()}`}</span>}
          </div>
        )}
        {/* Whose it is comes first: it is what Assign on the list opens. */}
        {!fixed && (
          <form className="inline-form" onSubmit={(e) => {
            e.preventDefault()
            void act.run(async () => {
              if (owner) {
                await assign(box.id, Number(owner))
              } else {
                if (!(await ask(`${box.address} will have no Hearth account. It leaves ${box.hearth?.person ?? 'its person'}'s Mail and phone.`, 'Unassign'))) return
                await api('DELETE', `/admin/mail/mailboxes/${box.id}/owner`)
                toast('Unassigned')
              }
              await onChanged()
              onClose()
            })
          }}>
            <PersonSelect id="mailadm-owner" people={choices} value={owner} onChange={setOwner} />
            <Button type="submit" busy={act.busy} disabled={owner === ownerNow}>{!owner ? 'Unassign' : ownerNow ? 'Move' : 'Assign'}</Button>
          </form>
        )}
        <form id="mailadm-mailbox" className="stack" onSubmit={save}>
          <Field label="Name" maxLength={128} disabled={member} value={f.fullName} onChange={(e) => setF({ ...f, fullName: e.target.value })} />
          <Field label="Quota (GB)" type="number" inputMode="decimal" min={0} step="any" placeholder="Server's own" value={f.quota}
            onChange={(e) => setF({ ...f, quota: e.target.value })} />
          <p className="muted mailadm-use">{`Used ${usage(box.usedBytes, 0)}`}</p>
          <AddressChips label="Aliases" value={f.aliases} placeholder={`name@${domain}`} onChange={(aliases) => setF({ ...f, aliases })} />
          {!phone && <div className="actions"><Button kind="primary" type="submit" busy={act.busy}>Save</Button></div>}
        </form>
        {!fixed && (
          <form className="inline-form" onSubmit={(e) => {
            e.preventDefault()
            void act.run(async () => {
              await api('PUT', `/admin/mail/mailboxes/${box.id}/address`, { name })
              await onChanged()
              toast('Renamed')
              onClose()
            })
          }}>
            <div className="field">
              <label htmlFor="mailadm-rename">Address</label>
              <div className="mailadm-address">
                <input id="mailadm-rename" required maxLength={64} autoCapitalize="none" autoComplete="off" spellCheck={false} value={name}
                  onChange={(e) => setName(e.target.value.toLowerCase())} />
                <span className="muted">@{domain}</span>
              </div>
            </div>
            <Button type="submit" busy={act.busy} disabled={name === local || !name}>Rename</Button>
          </form>
        )}
        {canForward && <Forwarding box={box} onChanged={onChanged} />}
        <div><Button icon="trash" onClick={() => setDeleted(true)}>Deleted mail</Button></div>
        {deleted && <DeletedMail id={box.id} address={box.address} onClose={() => setDeleted(false)} />}
        <ErrorText error={act.error} />
        {!box.hearth && (
          <>
            <form className="inline-form" onSubmit={(e) => {
              e.preventDefault()
              void act.run(async () => {
                await api('PUT', `/admin/mail/mailboxes/${box.id}/password`, { password })
                setPassword('')
                toast('Password set')
              })
            }}>
              <PasswordField label="New password" required minLength={8} maxLength={256} autoComplete="new-password" value={password}
                onChange={(e) => setPassword(e.target.value)} />
              <Button type="submit" busy={act.busy}>Set</Button>
            </form>
            <div className="danger-zone">
              <Button kind="danger" icon="trash" busy={act.busy} onClick={() => void act.run(async () => {
                if (!(await ask(`Delete ${box.address} and all its mail?`, 'Delete mailbox'))) return
                await api('DELETE', `/admin/mail/mailboxes/${box.id}`)
                await onChanged()
                toast('Mailbox deleted')
                onClose()
              })}>Delete mailbox</Button>
            </div>
          </>
        )}
      </div>
    </Dialog>
  )
}

// Forwarding sends a mailbox's mail on to another address, here or
// elsewhere: the address with Save, a copy kept or not, and Stop.
function Forwarding({ box, onChanged }: { box: Mailbox; onChanged: () => Promise<void> }) {
  const [now, setNow] = useState(box.forward ?? null)
  const [to, setTo] = useState(now?.to ?? '')
  const [keepCopy, setKeepCopy] = useState(now?.keepCopy ?? true)
  const save = useAction(async (address: string) => {
    await api('PUT', `/admin/mail/mailboxes/${box.id}/forward`, { to: address, keepCopy })
    setNow(address ? { to: address, keepCopy } : null)
    setTo(address)
    await onChanged()
    toast(address ? 'Forwarded' : 'Forwarding stopped')
  })
  return (
    <form className="stack" aria-label="Forwarding" onSubmit={(e) => { e.preventDefault(); void save.run(to.trim().toLowerCase()) }}>
      <Field label="Forward to" type="email" required maxLength={320} autoCapitalize="none" autoComplete="off" spellCheck={false} placeholder="name@example.org" value={to}
        onChange={(e) => setTo(e.target.value)} />
      <div className="setting">
        <span className="setting-label">Keep a copy here</span>
        <Switch label="Keep a copy here" checked={keepCopy} onChange={setKeepCopy} />
      </div>
      <ErrorText error={save.error} />
      <div className="mailadm-removal-actions">
        <Button type="submit" busy={save.busy} disabled={!to.trim() || (to.trim().toLowerCase() === now?.to && keepCopy === now.keepCopy)}>{now ? 'Save forwarding' : 'Forward'}</Button>
        {now && <Button disabled={save.busy} onClick={() => void save.run('')}>Stop forwarding</Button>}
      </div>
    </form>
  )
}

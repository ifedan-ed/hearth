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
import { useEffect, useState, type FormEvent } from 'react'
import { api } from '../../../api/client'
import { usePhone } from '../../../lib/media'
import { ask, Avatar, Button, Dialog, Empty, ErrorText, Field, PasswordField, toast, useAction } from '../../../ui/ui'
import { AddressChips, AddressField, aliasAddresses, gbOf, guardFor, HearthBadge, mbOf, same, usage, type Domain, type Mailbox } from './parts'

export function MailboxList({ domain, list, reload, creating, onCreated }: {
  domain: Domain; list: Mailbox[]; reload: () => Promise<void>; creating: boolean; onCreated: () => void
}) {
  const [open, setOpen] = useState<Mailbox | null>(null)
  return (
    <>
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
              <span className="badges"><HearthBadge use={m.hearth} notLinked={m.notLinked} /></span>
            </li>
          ))}
        </ul>
      )}
      <NewMailbox domain={domain} open={creating} onClose={onCreated} onMade={reload} />
      {open && <MailboxDialog key={open.id} box={open} onClose={() => setOpen(null)} onChanged={reload} />}
    </>
  )
}

// NewMailbox makes a user mailbox on the domain: its address, name,
// password and quota.
function NewMailbox({ domain, open, onClose, onMade }: { domain: Domain; open: boolean; onClose: () => void; onMade: () => Promise<void> }) {
  const blank = { name: '', fullName: '', password: '', quota: '' }
  const [f, setF] = useState(blank)
  const phone = usePhone()
  useEffect(() => { if (open) setF(blank) }, [open])
  const make = useAction(async (e: FormEvent) => {
    e.preventDefault()
    await api('POST', `/admin/mail/domains/${domain.id}/mailboxes`, { name: f.name, fullName: f.fullName, password: f.password, quotaMb: mbOf(f.quota) })
    await onMade()
    toast('Mailbox made')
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
          <Field label="Quota (GB)" type="number" inputMode="decimal" min={0} step={0.5} placeholder="Server's own" value={f.quota}
            onChange={(e) => setF({ ...f, quota: e.target.value })} />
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
function MailboxDialog({ box, onClose, onChanged }: { box: Mailbox; onClose: () => void; onChanged: () => Promise<void> }) {
  const start = { fullName: box.name, quota: gbOf(box.quotaMb), aliases: aliasAddresses(box.aliases) }
  const [f, setF] = useState(start)
  const [password, setPassword] = useState('')
  const at = box.address.indexOf('@')
  const local = box.address.slice(0, at)
  // The address offered when the person's name changed, else its own.
  const [name, setName] = useState(box.hearth?.renameTo || local)
  const phone = usePhone()
  const act = useAction(async (fn: () => Promise<void>) => fn())
  const member = box.hearth?.kind === 'member'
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
            {box.hearth.person && <span className="muted">{box.hearth.person}</span>}
            {box.hearth.keptUntil && <span className="muted">{`Until ${new Date(box.hearth.keptUntil).toLocaleDateString()}`}</span>}
          </div>
        )}
        <form id="mailadm-mailbox" className="stack" onSubmit={save}>
          <Field label="Name" maxLength={128} disabled={member} value={f.fullName} onChange={(e) => setF({ ...f, fullName: e.target.value })} />
          <Field label="Quota (GB)" type="number" inputMode="decimal" min={0} step={0.5} placeholder="Server's own" value={f.quota}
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

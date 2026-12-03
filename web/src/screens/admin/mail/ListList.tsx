// Administration, Mailboxes, the Lists tab: a domain's mailing lists
// (mail to the list's address goes to every recipient, here or
// elsewhere), each one's name, aliases and recipients, a new one, and
// deletion.
import { useEffect, useState, type FormEvent } from 'react'
import { api } from '../../../api/client'
import { usePhone } from '../../../lib/media'
import { Icon } from '../../../ui/icons'
import { ask, Button, Dialog, Empty, ErrorText, Field, toast, useAction } from '../../../ui/ui'
import { AddressChips, AddressField, aliasAddresses, guardFor, same, type Domain, type List } from './parts'

export function ListList({ domain, list, mailboxes, reload, creating, onCreated }: {
  domain: Domain; list: List[]; mailboxes: string[]; reload: () => Promise<void>; creating: boolean; onCreated: () => void
}) {
  const [open, setOpen] = useState<List | null>(null)
  return (
    <>
      {list.length === 0 ? <Empty icon="list" text="No mailing lists" /> : (
        <ul className="list">
          {list.map((l) => (
            <li key={l.id}>
              <button className="list-main" onClick={() => setOpen(l)}>
                <span className="list-icon"><Icon name="list" /></span>
                <span className="list-text">
                  <span className="list-title">{l.address}</span>
                  <span className="muted">{[l.name, `${l.recipients?.length ?? 0} ${l.recipients?.length === 1 ? 'recipient' : 'recipients'}`].filter(Boolean).join(' · ')}</span>
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <ListEditor key={open?.id ?? (creating ? 'new' : 'none')} domain={domain} list={open} open={creating || open !== null} mailboxes={mailboxes}
        onClose={() => { setOpen(null); if (creating) onCreated() }} onChanged={reload} />
    </>
  )
}

// ListEditor makes a mailing list (list null) or changes one: its address
// (new only), name, aliases and recipients; Delete for an existing one.
function ListEditor({ domain, list, open, mailboxes, onClose, onChanged }: {
  domain: Domain; list: List | null; open: boolean; mailboxes: string[]; onClose: () => void; onChanged: () => Promise<void>
}) {
  const start = { name: '', fullName: list?.name ?? '', aliases: aliasAddresses(list?.aliases), recipients: list?.recipients ?? [] }
  const [f, setF] = useState(start)
  const phone = usePhone()
  useEffect(() => { if (open) setF(start) }, [open])
  const act = useAction(async (fn: () => Promise<void>) => fn())
  const changed = f.name !== '' || f.fullName !== start.fullName || !same(f.aliases, start.aliases) || !same(f.recipients, start.recipients)
  const save = (e: FormEvent) => {
    e.preventDefault()
    void act.run(async () => {
      if (list) await api('PUT', `/admin/mail/lists/${list.id}`, { fullName: f.fullName, aliases: f.aliases, recipients: f.recipients })
      else await api('POST', `/admin/mail/domains/${domain.id}/lists`, { name: f.name, fullName: f.fullName, recipients: f.recipients })
      await onChanged()
      toast(list ? 'Saved' : 'Mailing list made')
      onClose()
    })
  }
  const label = list ? 'Save' : 'Make'
  return (
    <Dialog open={open} title={list ? list.address : 'New mailing list'} onClose={() => { act.setError(null); onClose() }} page="close" guard={guardFor(changed)}
      action={<Button kind="primary" type="submit" form="mailadm-list" busy={act.busy}>{label}</Button>}>
      {open && (
        <div className="stack">
          <form id="mailadm-list" className="stack" onSubmit={save}>
            {!list && <AddressField domain={domain.name} value={f.name} onChange={(name) => setF({ ...f, name })} />}
            <Field label="Name" maxLength={128} value={f.fullName} onChange={(e) => setF({ ...f, fullName: e.target.value })} />
            {list && <AddressChips label="Aliases" value={f.aliases} placeholder={`name@${domain.name}`} onChange={(aliases) => setF({ ...f, aliases })} />}
            <AddressChips label="Recipients" value={f.recipients} placeholder="name@example.org" suggestions={mailboxes.filter((a) => !f.recipients.includes(a))}
              onChange={(recipients) => setF({ ...f, recipients })} />
            {!phone && <div className="actions"><Button kind="primary" type="submit" busy={act.busy}>{label}</Button></div>}
          </form>
          <ErrorText error={act.error} />
          {list && (
            <div className="danger-zone">
              <Button kind="danger" icon="trash" busy={act.busy} onClick={() => void act.run(async () => {
                if (!(await ask(`Delete the mailing list ${list.address}?`, 'Delete mailing list'))) return
                await api('DELETE', `/admin/mail/lists/${list.id}`)
                await onChanged()
                toast('Mailing list deleted')
                onClose()
              })}>Delete mailing list</Button>
            </div>
          )}
        </div>
      )}
    </Dialog>
  )
}

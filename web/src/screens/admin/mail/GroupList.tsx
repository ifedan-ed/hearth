// Administration, Mailboxes, the Groups tab: a domain's group mailboxes
// (shared by their members) and each one's name, quota, aliases and
// members, a new one, and deletion. Members are user mailboxes, named by
// address; the domain's own are offered as the field's suggestions.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../../api/client'
import { useData } from '../../../lib/data'
import { usePhone } from '../../../lib/media'
import { Icon } from '../../../ui/icons'
import { ask, Button, Dialog, Empty, ErrorText, Field, toast, useAction } from '../../../ui/ui'
import { Waiting } from '../../../ui/waiting'
import { AddressChips, AddressField, aliasAddresses, gbOf, guardFor, mbOf, same, usage, type Domain, type Group } from './parts'

export function GroupList({ domain, list, mailboxes, reload, creating, onCreated }: {
  domain: Domain; list: Group[]; mailboxes: string[]; reload: () => Promise<void>; creating: boolean; onCreated: () => void
}) {
  const [open, setOpen] = useState<Group | null>(null)
  return (
    <>
      {list.length === 0 ? <Empty icon="users" text="No group mailboxes" /> : (
        <ul className="list">
          {list.map((g) => (
            <li key={g.id}>
              <button className="list-main" onClick={() => setOpen(g)}>
                <span className="list-icon"><Icon name="users" /></span>
                <span className="list-text">
                  <span className="list-title">{g.address}</span>
                  <span className="muted">{[g.name, usage(g.usedBytes, g.quotaMb)].filter(Boolean).join(' · ')}</span>
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <NewGroup domain={domain} open={creating} onClose={onCreated} onMade={reload} />
      {open && <GroupDialog key={open.id} group={open} mailboxes={mailboxes} onClose={() => setOpen(null)} onChanged={reload} />}
    </>
  )
}

function NewGroup({ domain, open, onClose, onMade }: { domain: Domain; open: boolean; onClose: () => void; onMade: () => Promise<void> }) {
  const blank = { name: '', fullName: '', quota: '' }
  const [f, setF] = useState(blank)
  const phone = usePhone()
  useEffect(() => { if (open) setF(blank) }, [open])
  const make = useAction(async (e: FormEvent) => {
    e.preventDefault()
    await api('POST', `/admin/mail/domains/${domain.id}/groups`, { name: f.name, fullName: f.fullName, quotaMb: mbOf(f.quota) })
    await onMade()
    toast('Group mailbox made')
    onClose()
  })
  return (
    <Dialog open={open} title="New group mailbox" onClose={() => { make.setError(null); onClose() }} page="close" guard={guardFor(f.name !== '' || f.fullName !== '')}
      action={<Button kind="primary" type="submit" form="mailadm-new-group" busy={make.busy}>Make</Button>}>
      {open && (
        <form id="mailadm-new-group" className="stack" onSubmit={(e) => void make.run(e)}>
          <AddressField domain={domain.name} value={f.name} onChange={(name) => setF({ ...f, name })} />
          <Field label="Name" maxLength={128} value={f.fullName} onChange={(e) => setF({ ...f, fullName: e.target.value })} />
          <Field label="Quota (GB)" type="number" inputMode="decimal" min={0} step="any" placeholder="Server's own" value={f.quota}
            onChange={(e) => setF({ ...f, quota: e.target.value })} />
          <ErrorText error={make.error} />
          {!phone && <div className="actions"><Button kind="primary" type="submit" busy={make.busy}>Make</Button></div>}
        </form>
      )}
    </Dialog>
  )
}

// GroupDialog is one group mailbox: name, quota, aliases and members,
// saved together (the group, then its members), and Delete.
function GroupDialog({ group, mailboxes, onClose, onChanged }: { group: Group; mailboxes: string[]; onClose: () => void; onChanged: () => Promise<void> }) {
  const members = useData(() => api<Schemas['MailMembersOutputBody']>('GET', `/admin/mail/groups/${group.id}/members`), [group.id])
  const start = { fullName: group.name, quota: gbOf(group.quotaMb), aliases: aliasAddresses(group.aliases) }
  const [f, setF] = useState(start)
  const [who, setWho] = useState<string[] | null>(null)
  const phone = usePhone()
  const had = (members.data?.members ?? []).map((m) => m.address)
  useEffect(() => { if (members.data && who === null) setWho(had) }, [members.data])
  const act = useAction(async (fn: () => Promise<void>) => fn())
  const changed = f.fullName !== start.fullName || f.quota !== start.quota || !same(f.aliases, start.aliases) || (who !== null && !same(who, had))
  const save = (e?: FormEvent) => {
    e?.preventDefault()
    void act.run(async () => {
      // As a mailbox's: a quota left alone is sent as it is, not rounded.
      const quotaMb = f.quota === start.quota ? group.quotaMb : mbOf(f.quota)
      await api('PUT', `/admin/mail/groups/${group.id}`, { fullName: f.fullName, quotaMb, aliases: f.aliases })
      if (who !== null && !same(who, had)) await api('PUT', `/admin/mail/groups/${group.id}/members`, { members: who })
      await onChanged()
      toast('Saved')
      onClose()
    })
  }
  const domain = group.address.slice(group.address.indexOf('@') + 1)
  return (
    <Dialog open title={group.address} onClose={onClose} page="close" guard={guardFor(changed)}
      action={<Button kind="primary" type="submit" form="mailadm-group" busy={act.busy}>Save</Button>}>
      <div className="stack">
        <form id="mailadm-group" className="stack" onSubmit={save}>
          <Field label="Name" maxLength={128} value={f.fullName} onChange={(e) => setF({ ...f, fullName: e.target.value })} />
          <Field label="Quota (GB)" type="number" inputMode="decimal" min={0} step="any" placeholder="Server's own" value={f.quota}
            onChange={(e) => setF({ ...f, quota: e.target.value })} />
          <AddressChips label="Aliases" value={f.aliases} placeholder={`name@${domain}`} onChange={(aliases) => setF({ ...f, aliases })} />
          {who === null ? <Waiting error={members.error} retry={members.reload} /> : (
            <AddressChips label="Members" value={who} placeholder={`name@${domain}`} suggestions={mailboxes.filter((a) => !who.includes(a))} onChange={setWho} />
          )}
          {!phone && <div className="actions"><Button kind="primary" type="submit" busy={act.busy}>Save</Button></div>}
        </form>
        <ErrorText error={act.error} />
        <div className="danger-zone">
          <Button kind="danger" icon="trash" busy={act.busy} onClick={() => void act.run(async () => {
            if (!(await ask(`Delete ${group.address} and all its mail?`, 'Delete group mailbox'))) return
            await api('DELETE', `/admin/mail/groups/${group.id}`)
            await onChanged()
            toast('Group mailbox deleted')
            onClose()
          })}>Delete group mailbox</Button>
        </div>
      </div>
    </Dialog>
  )
}

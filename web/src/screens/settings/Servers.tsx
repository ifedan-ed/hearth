// Settings, Other servers (internal/talk invites.go): the people of other
// servers one is in touch with, and inviting them: a link to send, or the
// link or code somebody sent. Other servers send people here to accept an
// invitation, with it in the address (?token=, ?providerDomain=).
import { useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { when } from '../../lib/format'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { SettingRow, SettingsGroup } from '../../shell/Sections'
import { usePages } from '../../ui/find'
import { Copy } from '../../ui/copy'
import { ask, Button, Dialog, Empty, ErrorText, Field, IconButton, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'

type Contact = Schemas['TalkServerContact']
type Invitation = Schemas['TalkInvitation']

// brought is the invitation in the address, if any.
function brought() {
  const q = new URLSearchParams(location.search)
  const token = q.get('token'), server = q.get('providerDomain')
  return token && server ? { server: server.replace(/^https:\/\//, ''), invitation: `${token}@${server}` } : null
}

export default function Servers() {
  const pages = usePages('Find people')
  const people = useData(() => api<Schemas['ServerContactsOutputBody']>('GET', `/server-contacts?${pages.query}`), [pages.query])
  const open = useData(() => api<{ invitations: Invitation[] }>('GET', '/server-invites'))
  const [from, setFrom] = useState(brought)
  // The invitation being typed; null: the dialog is closed.
  const [typed, setTyped] = useState<string | null>(null)
  const error = people.error ?? open.error
  useUsable(people.data !== null || error !== null)
  const invite = useAction(async () => {
    await api('POST', '/server-invites')
    await open.reload()
  })
  const act = useAction(async (path: string) => {
    await api('DELETE', path)
    await Promise.all([people.reload(), open.reload()])
  })
  const close = () => {
    if (from) navigate(location.pathname, true)
    setFrom(null)
    setTyped(null)
  }
  const accept = useAction(async (e: FormEvent) => {
    e.preventDefault()
    const p = await api<Contact>('POST', '/server-invites/accept', { invitation: from?.invitation ?? typed })
    close()
    await people.reload()
    toast(`${p.name} added`)
  })
  const remove = async (p: Contact) => {
    if (await ask(`Remove ${p.name}?`, 'Remove')) await act.run(`/server-contacts/${p.id}`)
  }
  if (error) return <NotNow error={error} retry={() => Promise.all([people.reload(), open.reload()])} />
  const list = people.data?.people, invitations = open.data?.invitations
  return (
    <div className="stack">
      <SettingsGroup title="Invitations" list={!!invitations?.length} action={<>
        <Button onClick={() => { accept.setError(null); setTyped('') }}>Accept</Button>
        <Button icon="plus" busy={invite.busy} onClick={() => void invite.run()}>Invite</Button>
      </>}>
        {invitations?.length === 0 && <Empty icon="link" text="No open invitations" />}
        {invitations?.map((i) => (
          <SettingRow key={i.id} item title={<Copy value={i.link} label="Invitation link" />} detail={`Until ${when(i.expiresAt)}`}>
            <IconButton icon="trash" label="Delete invitation" disabled={act.busy} onClick={() => void act.run(`/server-invites/${i.id}`)} />
          </SettingRow>
        ))}
      </SettingsGroup>
      <ErrorText error={invite.error ?? act.error} />
      <SettingsGroup title="People" list={!!list?.length} action={(!!list?.length || pages.words) && pages.find}>
        {list?.length === 0 && <Empty icon="globe" text={pages.words ? 'Nothing found' : 'Nobody yet'} />}
        {list?.map((p) => (
          <SettingRow key={p.id} item icon="user" title={p.name} detail={p.address}>
            {!p.chat && <IconButton icon="trash" label={`Remove ${p.name}`} disabled={act.busy} onClick={() => void remove(p)} />}
          </SettingRow>
        ))}
      </SettingsGroup>
      {pages.pager(list?.length, people.data?.total)}
      <Dialog open={!!from || typed !== null} title="Accept invitation" onClose={close}>
        <form className="stack" onSubmit={(e) => void accept.run(e)}>
          {from ? <p>From somebody on <strong>{from.server}</strong></p>
            : <Field label="Link or code" required maxLength={1000} autoCapitalize="none" autoComplete="off" spellCheck={false}
              value={typed ?? ''} onChange={(e) => setTyped(e.target.value)} />}
          <ErrorText error={accept.error} />
          <div className="actions">
            <Button type="button" onClick={close}>Cancel</Button>
            <Button kind="primary" type="submit" busy={accept.busy}>Accept</Button>
          </div>
        </form>
      </Dialog>
    </div>
  )
}

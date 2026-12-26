// Administration, Security, Connected servers (internal/ocm
// servers.go): the other Hearth servers whose people are found by name in
// Share with, once both servers list each other.
import { useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { SettingRow, SettingsGroup } from '../../shell/Sections'
import { ask, Button, Dialog, Empty, ErrorText, Field, IconButton, useAction } from '../../ui/ui'

const at = '/admin/connected-servers'

export function ConnectedServers() {
  const { data, error, reload } = useData(() => api<Schemas['ConnectedServersOutputBody']>('GET', at))
  // The address being typed; null: the dialog is closed.
  const [address, setAddress] = useState<string | null>(null)
  const add = useAction(async (e: FormEvent) => {
    e.preventDefault()
    await api('POST', at, { address })
    setAddress(null)
    await reload()
  })
  const remove = useAction(async (s: Schemas['ConnectedServer']) => {
    if (!(await ask(`Remove ${host(s)}? What is already shared stays shared.`, 'Remove'))) return
    await api('DELETE', `${at}/${s.id}`)
    await reload()
  })
  return (
    <>
      <SettingsGroup title="Connected servers" list={!!data?.servers.length} action={<Button icon="plus" onClick={() => { add.setError(null); setAddress('') }}>Add server</Button>}>
        {data?.servers.length === 0 && <Empty icon="globe" text="No connected servers" />}
        {data?.servers.map((s) => (
          <SettingRow key={s.id} item icon="globe" title={host(s)}>
            <IconButton icon="trash" label={`Remove ${host(s)}`} disabled={remove.busy} onClick={() => void remove.run(s)} />
          </SettingRow>
        ))}
      </SettingsGroup>
      <ErrorText error={error ?? remove.error} />
      <Dialog open={address !== null} title="Add server" onClose={() => setAddress(null)}>
        <form className="stack" onSubmit={(e) => void add.run(e)}>
          <Field label="Address" required maxLength={300} inputMode="url" autoCapitalize="none" autoComplete="off" spellCheck={false} placeholder="cloud.example.org"
            value={address ?? ''} onChange={(e) => setAddress(e.target.value)} />
          <ErrorText error={add.error} />
          <div className="actions"><Button kind="primary" type="submit" busy={add.busy}>Add server</Button></div>
        </form>
      </Dialog>
    </>
  )
}

const host = (s: Schemas['ConnectedServer']) => s.address.replace(/^https:\/\//, '')

// Search (a person's settings): whether their mail is searched (on
// unless they switch it off: off takes it out of the content index at
// once), a button that clears what personal ranking recorded about
// them, and folders of their own files kept out of the index, so they
// are not found in contents or by the Copilot's search. Added by path,
// removed by one button.
import { useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { SettingRow, SettingsGroup, SettingsPad } from '../../shell/Sections'
import { Button, ErrorText, Loading, Switch, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import '../settings/settings.css'
import './index.css'

type List = Schemas['IndexExcludedOutputBody']
type MailSearch = Schemas['MailSemanticOutputBody']

export function PersonalIndex() {
  const { data, error, reload } = useData(() => api<List>('GET', '/me/index'))
  // Mail's switch; null while loading, and for a person without Mail.
  const mail = useData(() => api<MailSearch>('GET', '/mail/semantic').catch(() => null))
  const setMail = useAction(async (enabled: boolean) => {
    await api('PUT', '/mail/semantic', { enabled })
    await mail.reload()
  })
  useUsable(data !== null || error !== null)
  const [path, setPath] = useState('')
  const add = useAction(async (e: FormEvent) => {
    e.preventDefault()
    await api('POST', '/me/index/excluded', { path })
    setPath('')
    await reload()
    toast('Kept out of search')
  })
  const remove = useAction(async (id: number) => {
    await api('DELETE', `/me/index/excluded/${id}`)
    await reload()
  })
  const clear = useAction(async () => {
    await api('DELETE', '/me/index/signals')
    toast('Cleared')
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  const list = data.folders ?? []
  return (
    <div className="stack ix">
      <SettingsGroup label="Searched">
        {mail.data && (
          <SettingRow icon="mail" title="Mail" detail="Your messages found by meaning">
            <Switch label="Mail" checked={mail.data.enabled} disabled={setMail.busy} onChange={(on) => void setMail.run(on)} />
          </SettingRow>
        )}
        <SettingRow icon="history" title="Personal ranking" detail="What you open, to put it first">
          <Button onClick={() => void clear.run()} busy={clear.busy}>Clear</Button>
        </SettingRow>
      </SettingsGroup>
      <SettingsGroup title="Folders kept out of search">
        {list.map((f) => (
          <SettingRow key={f.id} icon="folder" title={f.path}>
            <Button onClick={() => void remove.run(f.id)} busy={remove.busy}>Search again</Button>
          </SettingRow>
        ))}
        <SettingsPad>
          <form className="ix-add" onSubmit={(e) => void add.run(e)}>
            <input value={path} onChange={(e) => setPath(e.target.value)} placeholder="/Folder" aria-label="Folder to keep out of search" required />
            <Button type="submit" busy={add.busy}>Keep out</Button>
          </form>
        </SettingsPad>
      </SettingsGroup>
      <ErrorText error={add.error ?? remove.error ?? setMail.error ?? clear.error} />
    </div>
  )
}

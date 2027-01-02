// Immich's settings sections: a person's connection (Settings, Immich:
// the address, the admins' default filled in, and their own API key) and
// the admins' default address (Administration, Immich).
import { useState } from 'react'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import type { ScreenProps } from '../../shell/modules'
import { SettingRow, SettingsGroup, SettingsPad } from '../../shell/Sections'
import { Button, ErrorText, Field, Loading, ask, toast, useAction } from '../../ui/ui'
import { PasswordField } from '../../ui/rarer'
import { NotNow } from '../../ui/waiting'
import { immichApi } from './api'

/** Personal connects the person's own Immich. */
export function Personal({ boot, setBoot }: ScreenProps) {
  const { data, setData, error, reload } = useData(() => immichApi.status())
  useUsable(data !== null || error !== null)
  const [url, setUrl] = useState<string | null>(null)
  const [key, setKey] = useState('')
  const connect = useAction(async () => {
    const st = await immichApi.connect((url ?? data?.defaultUrl ?? '').trim(), key.trim())
    setData(st)
    setKey('')
    setBoot({ ...boot, immich: true, immichSend: st.send })
    toast('Connected')
  })
  const disconnect = useAction(async () => {
    if (!(await ask('Disconnect Immich?', 'Disconnect'))) return
    await immichApi.disconnect()
    setData({ ...data!, connected: false, url: '', name: '' })
    setBoot({ ...boot, immich: false, immichSend: false })
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  if (data.connected) {
    return (
      <SettingsGroup label="Immich">
        <SettingRow icon="photos" title={data.url} detail={data.name}>
          <Button onClick={() => void disconnect.run()} busy={disconnect.busy}>Disconnect</Button>
        </SettingRow>
        {!data.send && <SettingRow icon="upload" title="Send to Immich" detail="The key lacks asset.upload" />}
        {!data.people && <SettingRow icon="people" title="People in Photos" detail="The key lacks person.read" />}
        {(!data.favourite || !data.trash) && <SettingRow icon="star" title="Favourite and Delete" detail="The key lacks asset.update or asset.delete" />}
        <ErrorText error={disconnect.error} />
      </SettingsGroup>
    )
  }
  return (
    <SettingsGroup label="Immich"><SettingsPad>
    <form className="stack narrow" onSubmit={(e) => { e.preventDefault(); void connect.run() }}>
      <Field label="Address" type="url" inputMode="url" autoComplete="url" placeholder="https://photos.example.org"
        value={url ?? data.defaultUrl} onChange={(e) => setUrl(e.target.value)} required />
      <PasswordField label="API key" autoComplete="off" value={key} onChange={(e) => setKey(e.target.value)} required />
      <ErrorText error={connect.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={connect.busy}>Connect</Button></div>
    </form>
    </SettingsPad></SettingsGroup>
  )
}

/** Admin sets the address offered to everyone who connects. */
export function Admin() {
  const { data, setData, error, reload } = useData(() => immichApi.admin())
  useUsable(data !== null || error !== null)
  const [url, setUrl] = useState<string | null>(null)
  const save = useAction(async () => {
    setData(await immichApi.setDefault((url ?? '').trim()))
    setUrl(null)
    toast('Saved')
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  return (
    <SettingsGroup label="Immich"><SettingsPad>
    <form className="stack narrow" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
      <Field label="Default address" type="url" inputMode="url" placeholder="https://photos.example.org"
        value={url ?? data.defaultUrl} onChange={(e) => setUrl(e.target.value)} />
      <ErrorText error={save.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={save.busy} disabled={url === null}>Save</Button></div>
    </form>
    </SettingsPad></SettingsGroup>
  )
}

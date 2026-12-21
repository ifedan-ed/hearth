// Immich's settings sections: a person's connection (Settings, Immich:
// the address, the admins' default filled in, and their own API key) and
// the admins' default address (Administration, Immich).
import { useState } from 'react'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import type { ScreenProps } from '../../shell/modules'
import { Button, ErrorText, Field, Loading, PasswordField, ask, toast, useAction } from '../../ui/ui'
import { immichApi } from './api'
import './immich.css'

/** Personal connects the person's own Immich. */
export function Personal({ boot, setBoot }: ScreenProps) {
  const { data, setData, error } = useData(() => immichApi.status())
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
  if (error) return <ErrorText error={error} />
  if (!data) return <Loading />
  if (data.connected) {
    return (
      <div className="stack im-settings">
        <div className="setting">
          <span className="setting-label"><strong>{data.url}</strong>{data.name && <span className="muted">{data.name}</span>}</span>
          <Button onClick={() => void disconnect.run()} busy={disconnect.busy}>Disconnect</Button>
        </div>
        {!data.send && <p className="muted">To send pictures and videos to Immich, connect a key with asset.upload permission.</p>}
        {(!data.favourite || !data.trash) && <p className="muted">Favourite and Delete need the key's asset.update and asset.delete permissions.</p>}
        <ErrorText error={disconnect.error} />
      </div>
    )
  }
  return (
    <form className="stack im-settings" onSubmit={(e) => { e.preventDefault(); void connect.run() }}>
      <Field label="Address" type="url" inputMode="url" autoComplete="url" placeholder="https://photos.example.org"
        value={url ?? data.defaultUrl} onChange={(e) => setUrl(e.target.value)} required />
      <PasswordField label="API key" autoComplete="off" value={key} onChange={(e) => setKey(e.target.value)} required />
      <ErrorText error={connect.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={connect.busy}>Connect</Button></div>
    </form>
  )
}

/** Admin sets the address offered to everyone who connects. */
export function Admin() {
  const { data, setData, error } = useData(() => immichApi.admin())
  useUsable(data !== null || error !== null)
  const [url, setUrl] = useState<string | null>(null)
  const save = useAction(async () => {
    setData(await immichApi.setDefault((url ?? '').trim()))
    setUrl(null)
    toast('Saved')
  })
  if (error) return <ErrorText error={error} />
  if (!data) return <Loading />
  return (
    <form className="stack im-settings" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
      <Field label="Default address" type="url" inputMode="url" placeholder="https://photos.example.org"
        value={url ?? data.defaultUrl} onChange={(e) => setUrl(e.target.value)} />
      <ErrorText error={save.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={save.busy} disabled={url === null}>Save</Button></div>
    </form>
  )
}

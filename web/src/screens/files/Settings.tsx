// Settings, Files: the upload folder, and whether shares from others go
// into one's files at once (the default) or wait under
// Files' Shared until added. Each is saved as soon as it is changed.
import { useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { ErrorText, Switch, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { loadUploadFolder, saveUploadFolder, UploadFolderRow, type UploadFolder } from './UploadFolder'
import '../settings/settings.css'
import './link.css'

type ShareSettings = Schemas['ShareSettings']

const shareLabel = 'Add shares to My files automatically'

/** Both settings in one load, side by side: the screen shows once both answered. */
const load = async () => {
  const [folder, shares] = await Promise.all([loadUploadFolder(), api<ShareSettings>('GET', '/me/share-settings')])
  return { folder, shares }
}

export function FilesSettings() {
  const { data, error, reload } = useData(load)
  const [folder, setFolder] = useState<UploadFolder | null>(null)
  const [shares, setShares] = useState<ShareSettings | null>(null)
  useUsable(data !== null || error !== null)
  const save = useAction(async (path: string) => {
    setFolder(await saveUploadFolder(path))
    toast('Saved')
  })
  const saveShares = useAction(async (addManually: boolean) => {
    setShares(await api<ShareSettings>('PUT', '/me/share-settings', { addManually }))
    toast('Saved')
  })
  if (error) return <NotNow error={error} retry={reload} />
  const manual = (shares ?? data?.shares)?.addManually ?? false
  return (
    <div className="stack">
      <UploadFolderRow value={folder ?? data?.folder ?? null} busy={save.busy} onPick={(p) => void save.run(p)} />
      <div className="setting">
        <span className="setting-label"><strong>{shareLabel}</strong></span>
        <Switch label={shareLabel} checked={!manual} disabled={data === null || saveShares.busy}
          onChange={(auto) => void saveShares.run(!auto)} />
      </div>
      <ErrorText error={save.error ?? saveShares.error} />
    </div>
  )
}

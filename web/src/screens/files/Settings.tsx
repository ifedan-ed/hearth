// Settings, Files: the upload folder, saved as soon as one is chosen.
import { useState } from 'react'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { ErrorText, toast, useAction } from '../../ui/ui'
import { loadUploadFolder, saveUploadFolder, UploadFolderRow, type UploadFolder } from './UploadFolder'
import '../settings/settings.css'
import './link.css'

export function FilesSettings() {
  const { data, error } = useData(loadUploadFolder)
  const [mine, setMine] = useState<UploadFolder | null>(null)
  useUsable(data !== null || error !== null)
  const save = useAction(async (path: string) => {
    setMine(await saveUploadFolder(path))
    toast('Saved')
  })
  if (error) return <ErrorText error={error} />
  return (
    <div className="stack">
      <UploadFolderRow value={mine ?? data} busy={save.busy} onPick={(p) => void save.run(p)} />
      <ErrorText error={save.error} />
    </div>
  )
}

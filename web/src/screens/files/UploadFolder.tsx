// The upload folder: where Home's Upload (and a link's file, unless
// another folder is picked) goes. One row, the folder and Change (the
// folder picker, loaded when pressed), in Settings, Files and in Home's
// Customize; the screen around it decides when the choice is saved.
import { lazy, Suspense, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { Button } from '../../ui/ui'
import { folderWords } from './paths'
// The row is a setting's on Home too, where Settings' screens are not loaded.
import '../settings/settings.css'
import './link.css'

export type UploadFolder = Schemas['UploadFolder']

const PickFolder = lazy(() => import('./PickFolder').then((m) => ({ default: m.PickFolder })))

/** Read the person's upload folder. */
export const loadUploadFolder = () => api<UploadFolder>('GET', '/me/upload-folder')

/** Save it: path "/" is the top of their files. */
export const saveUploadFolder = (path: string) => api<UploadFolder>('PUT', '/me/upload-folder', { path })

/** The row: label, where uploads go now, and Change. */
export function UploadFolderRow({ value, onPick, busy }: { value: UploadFolder | null; onPick: (path: string) => void; busy?: boolean }) {
  const [choosing, setChoosing] = useState(false)
  const where = value === null ? '' : value.gone ? 'Folder not found' : folderWords(value.path)
  return (
    <div className="setting upload-folder">
      <span className="setting-label"><strong id="upload-folder-label">Upload folder</strong></span>
      <span className="upload-folder-where" aria-labelledby="upload-folder-label" title={value?.path}>{where}</span>
      <Button onClick={() => setChoosing(true)} busy={busy} disabled={value === null}>Change</Button>
      {choosing && (
        <Suspense fallback={null}>
          <PickFolder title="Upload folder" action="Choose" start={value && !value.gone ? value.path : '/'}
            onClose={() => setChoosing(false)} onPick={(p) => { setChoosing(false); onPick(p) }} />
        </Suspense>
      )}
    </div>
  )
}

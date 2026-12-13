// Home's Upload menu and its dialogs, a chunk fetched on the first press
// of Upload (home/parts.tsx, useUpload): Upload files, Upload a folder,
// From a link (the server downloads it: screens/files/LinkDialog), and
// Choose folder, which sends the next upload to another folder than the
// person's upload folder, for that once. Also the picker of the upload
// folder itself, opened from the folder shown beside Upload.
import { lazy, Suspense, useEffect, useState } from 'react'
import type { Schemas } from '../api/client'
import { useMoreIcons } from '../ui/icons'
import { RowMenu } from '../ui/rowmenu'
import { canPickFolders } from '../screens/files/dropcapture'
import { saveUploadFolder } from '../screens/files/UploadFolder'
import { uploadFolder } from './parts'

const LinkDialog = lazy(() => import('../screens/files/LinkDialog').then((m) => ({ default: m.LinkDialog })))
const PickFolder = lazy(() => import('../screens/files/PickFolder').then((m) => ({ default: m.PickFolder })))

export function UploadMenu({ at, close, once, setOnce, pickFiles, pickFolder }: {
  at: { x: number; y: number }; close: () => void; once: string | null; setOnce: (f: string | null) => void
  pickFiles: () => void; pickFolder: () => void
}) {
  // The menu's icons are not among the first page's.
  useMoreIcons(true)
  // What shows: the menu, a dialog, or nothing (then the parent lets go).
  // The menu closes itself before its action runs, so a dialog's action
  // sets its state in the same turn and the "nothing" never lands.
  const [shown, setShown] = useState<'menu' | 'none' | 'link' | 'choose'>('menu')
  const [start, setStart] = useState<string | null>(null)
  useEffect(() => { if (shown === 'none') close() }, [shown, close])
  // From a link starts in the folder this upload goes to.
  const link = () => {
    setShown('link')
    if (once) {
      setStart(once)
      setOnce(null)
      return
    }
    void uploadFolder().then((f) => setStart(f.gone ? '/' : f.path), () => setStart('/'))
  }
  const end = () => setShown('none')
  if (shown === 'link') return start === null ? null : <Suspense fallback={null}><LinkDialog folder={start} onClose={end} /></Suspense>
  if (shown === 'choose') {
    return (
      <Suspense fallback={null}>
        <PickFolder title="Upload to" action="Choose" start={once ?? '/'} onClose={end} onPick={(f) => { setOnce(f); end() }} />
      </Suspense>
    )
  }
  if (shown === 'none') return null
  return (
    <RowMenu at={at} close={() => setShown((s) => (s === 'menu' ? 'none' : s))} actions={[
      { label: 'Upload files', icon: 'upload', run: pickFiles },
      { label: 'Upload a folder', icon: 'folderUp', run: pickFolder, hidden: !canPickFolders() },
      { label: 'From a link…', icon: 'link', run: link },
      'sep',
      { label: 'Choose folder…', icon: 'folder', run: () => setShown('choose') },
    ]} />
  )
}

/** The upload folder's picker: the folder picked is saved as the person's
 *  upload folder (the setting Settings, Files and Customize show), and
 *  onSaved hears it as the server answered; a refusal (an end-to-end
 *  folder, one they may not add to) goes to onFailed in its words. */
export function UploadFolderPicker({ start, onClose, onSaved, onFailed }: {
  start: string; onClose: () => void; onSaved: (f: Schemas['UploadFolder']) => void; onFailed: (message: string) => void
}) {
  const pick = (path: string) => {
    onClose()
    saveUploadFolder(path).then(onSaved, (e: unknown) => onFailed(e instanceof Error ? e.message : 'Not saved'))
  }
  return (
    <Suspense fallback={null}>
      <PickFolder title="Upload folder" action="Choose" start={start} onClose={onClose} onPick={pick} />
    </Suspense>
  )
}

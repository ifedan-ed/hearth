// Home's Upload menu and its dialogs, a chunk fetched on the first press
// of Upload (home/parts.tsx, useUpload): Upload files, Upload a folder,
// From a link (the server downloads it: screens/files/LinkDialog), and
// Choose folder, which sends the next upload to another folder than the
// person's upload folder, for that once.
import { lazy, Suspense, useEffect, useState } from 'react'
import { useMoreIcons } from '../ui/icons'
import { RowMenu } from '../ui/rowmenu'
import { canPickFolders } from '../screens/files/dropcapture'
import { uploadFolder } from './parts'

const LinkDialog = lazy(() => import('../screens/files/LinkDialog').then((m) => ({ default: m.LinkDialog })))
const PickFolder = lazy(() => import('../screens/files/pick').then((m) => ({ default: m.PickFolder })))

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

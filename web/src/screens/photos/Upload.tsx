// Photos' Upload: photos and videos from the device into a folder of
// Files, through Files' own uploader (its question about names already
// there and its panel). The menu names the folder: Photos at the top of
// one's files, where the phones' backups go too, or another chosen. With no
// such folder the choice of one comes first.
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { RowMenu } from '../../ui/rowmenu'
import { can, filesApi, P } from '../files/fapi'
import { folderWords } from '../files/names'
import { fromInput, useUploader } from '../files/uploads'

const PickFolder = lazy(() => import('../files/PickFolder').then((m) => ({ default: m.PickFolder })))

const HOME = '/Photos'
// The timeline hears of new files by itself.
const heard = () => {}

/** at: where the menu opens, null while it is closed. */
export default function Upload({ at, close }: { at: { x: number; y: number } | null; close: () => void }) {
  const uploader = useUploader(heard)
  const input = useRef<HTMLInputElement>(null)
  const into = useRef(HOME)
  // Whether there is a Photos folder one may add to, asked as the menu opens.
  const [home, setHome] = useState<boolean | null>(null)
  const [choosing, setChoosing] = useState(false)
  useEffect(() => {
    if (!at) return
    let live = true
    setHome(null)
    filesApi.stat(HOME).then((it) => it.isDir && can(it, P.create) && it.crypt?.mode !== 'e2ee', () => false).then((yes) => {
      if (!live) return
      setHome(yes)
      if (yes) return
      setChoosing(true)
      close()
    })
    return () => { live = false }
    // close is a new function at every drawing; the menu is what is waited for.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [at])
  // The device's own picker, opened within the press that chose the folder.
  const pick = (folder: string) => {
    into.current = folder
    input.current?.click()
  }
  return (
    <>
      {at && home && <RowMenu at={at} close={close} actions={[
        { label: `Upload to Files › ${folderWords(HOME)}`, icon: 'upload', run: () => pick(HOME) },
        { label: 'Choose folder…', icon: 'folder', run: () => setChoosing(true) },
      ]} />}
      {choosing && <Suspense fallback={null}>
        <PickFolder title="Upload photos and videos to" action="Choose" onClose={() => setChoosing(false)} onPick={(f) => { setChoosing(false); pick(f) }} />
      </Suspense>}
      <input ref={input} type="file" multiple hidden accept="image/*,video/*" aria-label="Choose photos and videos"
        onChange={(e) => { void uploader.send(fromInput(e.target.files!), into.current); e.target.value = '' }} />
      {uploader.elements}
    </>
  )
}

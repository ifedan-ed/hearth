// The composer's + menu (docs/plans/talk.md, section 4b): files from the
// device (sealed into the chat), files shared from Files, a new document,
// spreadsheet, presentation or text document and a new whiteboard (made
// in the person's Talk folder, shared with the chat and opened), a
// thread, and the smart picker. Its own chunk, fetched when the + button
// is first pointed at or pressed; what each entry opens is a chunk too.
import { lazy, Suspense, useRef, useState } from 'react'
import { currentBoot } from '../../lib/boot'
import { navigate } from '../../lib/router'
import type { NewFileDialogProps } from '../../shell/modules'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { toast } from '../../ui/ui'
import { sendDeviceFile, shareIntoChat, talkFolder, uploadToTalkFolder } from './attach'
import { aboveButton } from './menuat'
import type { Room } from './store'

type Item = Parameters<NewFileDialogProps['onDone']>[0]

const PickFiles = lazy(() => import('../files/pick').then((m) => ({ default: m.PickFiles })))
const NewDocument = lazy(() => import('../office/NewDocument').then((m) => ({ default: m.NewDocument })))
const NewSpreadsheet = lazy(() => import('../office/NewDocument').then((m) => ({ default: m.NewSpreadsheet })))
const NewPresentation = lazy(() => import('../office/NewDocument').then((m) => ({ default: m.NewPresentation })))
const NewMarkdown = lazy(() => import('../files/NewText').then((m) => ({ default: m.NewMarkdownFile })))
const Sketch = lazy(() => import('../notes/SketchLoader'))
const SmartPicker = lazy(() => import('./picker'))

type Open = 'files' | 'document' | 'spreadsheet' | 'presentation' | 'text' | 'sketch' | 'picker' | null

// PlusMenu opens above the + button, then whatever was chosen.
export function PlusMenu({ anchor, room, onClose, onThread, onGifs, thread = 0 }: {
  anchor: DOMRect; room: Room; onClose: () => void; onThread?: () => void; onGifs?: () => void; thread?: number
}) {
  const [open, setOpen] = useState<Open>(null)
  const [folder, setFolder] = useState('')
  const input = useRef<HTMLInputElement>(null)
  // The menu closes before it runs the choice: an entry that opens a
  // dialog keeps this component (the check waits for the choice).
  const choosing = useRef(false)
  const office = !!currentBoot()?.office
  const run = async (f: () => Promise<void>) => {
    try {
      await f()
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Not done')
    }
  }
  const choose = (what: Exclude<Open, null>) => () => {
    choosing.current = true
    if (what === 'files' || what === 'picker') return setOpen(what)
    void run(async () => {
      setFolder(await talkFolder(room.id))
      setOpen(what)
    })
  }
  // made shares a new file into the chat and opens it where it is edited.
  const made = (it: Item, at: string) => void run(async () => {
    await shareIntoChat(room.id, it, thread)
    onClose()
    navigate(at)
  })
  const done = () => onClose()
  const actions: MenuAction[] = [
    { label: 'Upload from device', icon: 'upload', run: () => ((choosing.current = true), input.current?.click()) },
    { label: 'Share from Files', icon: 'files', run: choose('files') },
    'sep',
    { label: 'New document', icon: 'doc', hidden: !office, run: choose('document') },
    { label: 'New spreadsheet', icon: 'sheet', hidden: !office, run: choose('spreadsheet') },
    { label: 'New presentation', icon: 'slides', hidden: !office, run: choose('presentation') },
    { label: 'New text document', icon: 'text', run: choose('text') },
    { label: 'New whiteboard', icon: 'sketch', run: choose('sketch') },
    'sep',
    { label: 'Create a thread', icon: 'comment', hidden: !onThread, run: () => onThread?.() },
    { label: 'Smart picker', icon: 'embed', run: choose('picker') },
  ]
  const props = { folder, onClose: done }
  return (
    <>
      {!open && <RowMenu at={aboveButton(anchor, actions)} actions={actions} close={() => setTimeout(() => !choosing.current && onClose())} />}
      <input ref={input} type="file" multiple hidden aria-label="Upload from device" onChange={(e) => {
        const files = [...(e.target.files ?? [])]
        e.target.value = ''
        onClose()
        for (const f of files) void run(() => sendDeviceFile(room.id, f, thread))
      }} />
      <Suspense fallback={null}>
        {open === 'files' && <PickFiles title="Share from Files" action="Share" multiple accept={() => true} onClose={done}
          onPick={(items) => (onClose(), void run(async () => { for (const it of items) await shareIntoChat(room.id, it, thread) }))} />}
        {open === 'document' && <NewDocument {...props} onDone={(it) => made(it, `/office/${it.id}`)} />}
        {open === 'spreadsheet' && <NewSpreadsheet {...props} onDone={(it) => made(it, `/office/${it.id}`)} />}
        {open === 'presentation' && <NewPresentation {...props} onDone={(it) => made(it, `/office/${it.id}`)} />}
        {open === 'text' && <NewMarkdown {...props} onDone={(it) => made(it, `/files/id/${it.id}`)} />}
        {open === 'sketch' && <Sketch onClose={done} create={async (png) => {
          const name = `Whiteboard ${new Date().toISOString().slice(0, 16).replace('T', ' ').replace(':', '.')}.excalidraw.png`
          const it = await uploadToTalkFolder(room.id, new File([png], name, { type: 'image/png' }))
          await shareIntoChat(room.id, it, thread)
          return it.path
        }} />}
        {open === 'picker' && <SmartPicker room={room} thread={thread} onClose={done} onGifs={onGifs} />}
      </Suspense>
    </>
  )
}

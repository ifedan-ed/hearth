// The composer's + menu (docs/plans/talk.md, section 4b): files from the
// device (sealed into the chat), files shared from Files, a new document,
// spreadsheet, presentation or text document and a new whiteboard (made
// in the person's Talk folder, Talk/<chat>, shared with the chat's members
// to edit and opened over the chat, so its way back is the chat:
// opening.tsx), photos from the person's own Immich (when connected), a
// thread, and the smart picker. Its own chunk, fetched
// when the + button is first pointed at or pressed; what each entry opens
// is a chunk too.
import { lazy, Suspense, useRef, useState } from 'react'
import { currentBoot } from '../../lib/boot'
import type { NewFileDialogProps } from '../../shell/modules'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { toast } from '../../ui/ui'
import { CAN_EDIT, sendDeviceFiles, shareIntoChat, talkFolder, uploadToTalkFolder } from './attach'
import { aboveButton } from './menuat'
import type { Opening } from './opening'
import type { Room } from './store'

type Item = Parameters<NewFileDialogProps['onDone']>[0]

const PickFiles = lazy(() => import('../files/pick').then((m) => ({ default: m.PickFiles })))
const NewDocument = lazy(() => import('../office/NewDocument').then((m) => ({ default: m.NewDocument })))
const NewSpreadsheet = lazy(() => import('../office/NewDocument').then((m) => ({ default: m.NewSpreadsheet })))
const NewPresentation = lazy(() => import('../office/NewDocument').then((m) => ({ default: m.NewPresentation })))
const NewMarkdown = lazy(() => import('../files/NewText').then((m) => ({ default: m.NewMarkdownFile })))
const SmartPicker = lazy(() => import('./picker'))
const ImmichPicker = lazy(() => import('../immich/Picker').then((m) => ({ default: m.ImmichPicker })))

type Open = 'files' | 'immich' | 'document' | 'spreadsheet' | 'presentation' | 'text' | 'picker' | null

// PlusMenu opens above the + button, then whatever was chosen. onOpen
// opens a file over the chat (RoomPane's opening.tsx).
export function PlusMenu({ anchor, room, onClose, onOpen, onThread, onGifs, thread = 0 }: {
  anchor: DOMRect; room: Room; onClose: () => void; onOpen: (o: Opening) => void; onThread?: () => void; onGifs?: () => void; thread?: number
}) {
  const [open, setOpen] = useState<Open>(null)
  const [folder, setFolder] = useState('')
  const input = useRef<HTMLInputElement>(null)
  // The menu closes before it runs the choice: an entry that opens a
  // dialog keeps this component (the check waits for the choice).
  const choosing = useRef(false)
  const office = !!currentBoot()?.office?.enabled
  const run = async (f: () => Promise<void>) => {
    try {
      await f()
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Not done')
    }
  }
  const choose = (what: Exclude<Open, null>) => () => {
    choosing.current = true
    if (what === 'files' || what === 'picker' || what === 'immich') return setOpen(what)
    void run(async () => {
      setFolder(await talkFolder(room.id))
      setOpen(what)
    })
  }
  // made shares a new file into the chat for its members to edit and opens
  // it over the chat.
  const made = (it: Item) => void run(async () => {
    await shareIntoChat(room.id, it, thread, CAN_EDIT)
    onClose()
    onOpen({ item: it })
  })
  // A new whiteboard is a file once its first drawing is saved: made then
  // in the chat's folder, shared and put into the chat as a card.
  const whiteboard = () => {
    const name = `Whiteboard ${new Date().toISOString().slice(0, 16).replace('T', ' ').replace(':', '.')}.excalidraw.png`
    onClose()
    onOpen({
      title: name,
      create: async (png) => {
        const it = await uploadToTalkFolder(room.id, new File([png], name, { type: 'image/png' }))
        await shareIntoChat(room.id, it, thread, CAN_EDIT)
        return it.path
      },
    })
  }
  const done = () => onClose()
  const actions: MenuAction[] = [
    { label: 'Upload from device', icon: 'upload', run: () => ((choosing.current = true), input.current?.click()) },
    { label: 'Share from Files', icon: 'files', run: choose('files') },
    { label: 'From Immich', icon: 'photos', hidden: !currentBoot()?.immich, run: choose('immich') },
    'sep',
    { label: 'New document', icon: 'doc', hidden: !office, run: choose('document') },
    { label: 'New spreadsheet', icon: 'sheet', hidden: !office, run: choose('spreadsheet') },
    { label: 'New presentation', icon: 'slides', hidden: !office, run: choose('presentation') },
    { label: 'New text document', icon: 'text', run: choose('text') },
    { label: 'New whiteboard', icon: 'sketch', run: whiteboard },
    'sep',
    { label: 'Create a thread', icon: 'comment', hidden: !onThread, run: () => onThread?.() },
    { label: 'Smart picker', icon: 'embed', run: choose('picker') },
  ]
  // What the smart picker finds is this server's own, for its people; a
  // new document is a card, which an Encrypted chat between servers has not.
  const own = /^(New|Smart)/
  const offered = !room.far ? actions : room.standard ? actions.slice(0, -1) : actions.filter((a, i) => (a === 'sep' ? i > 4 : !own.test(a.label)))
  const props = { folder, onClose: done }
  return (
    <>
      {!open && <RowMenu at={aboveButton(anchor, offered)} actions={offered} close={() => setTimeout(() => !choosing.current && onClose())} />}
      <input ref={input} type="file" multiple hidden aria-label="Upload from device" onChange={(e) => {
        const files = [...(e.target.files ?? [])]
        e.target.value = ''
        onClose()
        // One after another, so they stand in the chat as they were chosen.
        void sendDeviceFiles(room.id, files, thread)
      }} />
      <Suspense fallback={null}>
        {open === 'files' && <PickFiles title="Share from Files" action="Share" multiple accept={() => true} onClose={done}
          onPick={(items) => (onClose(), void run(async () => { for (const it of items) await shareIntoChat(room.id, it, thread) }))} />}
        {open === 'immich' && <ImmichPicker action="Send" onClose={done}
          onPick={(files) => { onClose(); void sendDeviceFiles(room.id, files, thread) }} />}
        {open === 'document' && <NewDocument {...props} onDone={made} />}
        {open === 'spreadsheet' && <NewSpreadsheet {...props} onDone={made} />}
        {open === 'presentation' && <NewPresentation {...props} onDone={made} />}
        {open === 'text' && <NewMarkdown {...props} onDone={made} />}
        {open === 'picker' && <SmartPicker room={room} thread={thread} onClose={done} onGifs={onGifs} />}
      </Suspense>
    </>
  )
}

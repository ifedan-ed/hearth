// What Send on an open file does (SendFile.tsx): the menu, then the file
// saved as it is on screen, then Files' own Send to a chat over it (listed
// already while a quiet save runs), or a
// new mail with the file attached (the server attaches it, as Attach from
// Files does). Closing that mail comes back to the file
// (screens/mail/Composer.tsx).
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { handOver } from '../../lib/handover'
import { navigate } from '../../lib/router'
import { RowMenu } from '../../ui/rowmenu'
import { toast } from '../../ui/ui'
import { filesApi, reached, type Item } from './fapi'
import type { SendFileProps } from './SendFile'

const SendToChat = lazy(() => import('../talk/SendToChat'))

export default function Sending({ at, id, chat, mail, saved, quiet, onBusy }: SendFileProps & { at: { x: number; y: number }; onBusy: (b: boolean) => void }) {
  const [menu, setMenu] = useState(true)
  const [item, setItem] = useState<Item | null>(null)
  // Left while it was being saved: nothing opens over where they are now.
  const here = useRef(true)
  useEffect(() => { here.current = true; return () => { here.current = false } }, [])
  // The quiet save begun as the chats were listed. The first sending takes
  // its outcome; one tried again saves again.
  const begun = useRef<Promise<Item> | null>(null)
  const savedItem = async () => { await saved(); return filesApi.byId(id) }
  const fresh = () => {
    const now = begun.current ?? savedItem()
    begun.current = null
    return now
  }
  const send = async (then: (it: Item) => void, listed = false) => {
    onBusy(true)
    try {
      if (listed) {
        begun.current = savedItem()
        // Said when a chat is chosen.
        begun.current.catch(() => {})
      } else if ((await saved()) === false) return
      const it = await filesApi.byId(id)
      if (here.current) then(it)
    } catch (e) {
      const why = reached(e)
      if (here.current) toast(why instanceof Error ? why.message : 'Not sent')
    } finally {
      onBusy(false)
    }
  }
  // On the page itself: Office's editor kept ready lies over its screen.
  if (menu) {
    return createPortal(<RowMenu at={at} close={() => setMenu(false)} actions={[
      { label: 'Send to a chat', icon: 'chat', hidden: !chat, run: () => void send(setItem, quiet) },
      { label: 'Send by mail', icon: 'mail', hidden: !mail, run: () => void send((it) => { handOver({ item: it }); navigate('/mail/compose') }) },
    ]} />, document.body)
  }
  const close = () => setItem(null)
  return item && <Suspense fallback={null}><SendToChat items={[item]} fresh={quiet ? fresh : undefined} onDone={() => {}} onClose={close} /></Suspense>
}

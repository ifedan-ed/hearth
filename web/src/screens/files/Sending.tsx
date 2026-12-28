// What Send on an open file does (SendFile.tsx): the menu, then the file
// saved as it is on screen, then Files' own Send to a chat over it, or a
// new mail with the file attached (the server attaches it, as Attach from
// Files does). Closing that mail comes back to the file
// (screens/mail/Composer.tsx).
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { handOver } from '../../lib/handover'
import { navigate } from '../../lib/router'
import { RowMenu } from '../../ui/rowmenu'
import { toast } from '../../ui/ui'
import { filesApi, type Item } from './fapi'
import type { SendFileProps } from './SendFile'

const SendToChat = lazy(() => import('../talk/SendToChat'))

export default function Sending({ at, id, chat, mail, saved, onBusy }: SendFileProps & { at: { x: number; y: number }; onBusy: (b: boolean) => void }) {
  const [menu, setMenu] = useState(true)
  const [item, setItem] = useState<Item | null>(null)
  // Left while it was being saved: nothing opens over where they are now.
  const here = useRef(true)
  useEffect(() => { here.current = true; return () => { here.current = false } }, [])
  const send = async (then: (it: Item) => void) => {
    onBusy(true)
    try {
      if ((await saved()) === false) return
      const it = await filesApi.byId(id)
      if (here.current) then(it)
    } catch (e) {
      if (here.current) toast(e instanceof Error ? e.message : 'Not sent')
    } finally {
      onBusy(false)
    }
  }
  // On the page itself: Office's editor kept ready lies over its screen.
  if (menu) {
    return createPortal(<RowMenu at={at} close={() => setMenu(false)} actions={[
      { label: 'Send to a chat', icon: 'chat', hidden: !chat, run: () => void send(setItem) },
      { label: 'Send by mail', icon: 'mail', hidden: !mail, run: () => void send((it) => { handOver({ item: it }); navigate('/mail/compose') }) },
    ]} />, document.body)
  }
  const close = () => setItem(null)
  return item && <Suspense fallback={null}><SendToChat items={[item]} onDone={() => {}} onClose={close} /></Suspense>
}

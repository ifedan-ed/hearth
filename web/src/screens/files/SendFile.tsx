// Send, at the end of an open file's bar (an Office document's and a
// PDF's): a small menu, Send to a chat and Send by mail. Each is there
// only while its app is on for the person; without either there is no
// button. The menu and what follows (Sending.tsx) load on the press.
// Not in the native apps, whose chats and mail are their own screens.
import { lazy, Suspense, useState } from 'react'
import { currentBoot } from '../../lib/boot'
import { inApp } from '../../lib/inApp'
import { Button } from '../../ui/ui'

const Sending = lazy(() => import('./Sending'))

export type SendFileProps = {
  id: number
  // The person may share the file, and take a copy of it.
  chat: boolean
  mail: boolean
  // saved writes what is on screen and not in the file yet. false: it was
  // not, and the person knows why; nothing is sent.
  saved: () => Promise<boolean | void>
  // saved asks the person nothing: the chats are listed while it runs, and
  // only the sending waits for it.
  quiet?: boolean
}

export function SendFile({ disabled, ...file }: SendFileProps & { disabled?: boolean }) {
  const [at, setAt] = useState<{ x: number; y: number; n: number } | null>(null)
  const [busy, setBusy] = useState(false)
  const on = (app: string) => !inApp && !!currentBoot()?.apps.some((a) => a.id === app)
  const chat = file.chat && on('talk')
  const mail = file.mail && on('mail')
  if (!chat && !mail) return null
  return (
    <>
      <Button kind="ghost" icon="send" aria-label="Send" title="Send" aria-haspopup="menu" busy={busy} disabled={disabled}
        onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setAt({ x: r.left, y: r.bottom + 4, n: (at?.n ?? 0) + 1 }) }}>Send</Button>
      {at && <Suspense fallback={null}><Sending key={at.n} at={at} {...file} chat={chat} mail={mail} onBusy={setBusy} /></Suspense>}
    </>
  )
}

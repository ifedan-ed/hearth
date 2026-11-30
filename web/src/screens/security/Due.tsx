// The grace period's one question (docs/plans/organisations.md, O2): a
// person a two-factor policy covers, signed in without a way set up, is
// asked once per sign-in to set one up now or later. Its own chunk,
// loaded only when the sign-in says a grace period runs (Boot.twoFactorDue).
import { useState } from 'react'
import type { Schemas } from '../../api/client'
import { navigate } from '../../lib/router'
import { Button, Dialog } from '../../ui/ui'

const seenKey = 'hearth.two-factor-due'

// seen: asked already in this tab's sign-in (the session's due is the
// same object until the next sign-in, so its date says which).
function seen(until: string): boolean {
  try { return sessionStorage.getItem(seenKey) === until } catch { return false }
}

export default function Due({ due }: { due: Schemas['Due'] }) {
  const [open, setOpen] = useState(() => !seen(due.until))
  const close = () => {
    try { sessionStorage.setItem(seenKey, due.until) } catch { /* private mode: asked again next load */ }
    setOpen(false)
  }
  const until = new Date(due.until).toLocaleDateString(undefined, { day: 'numeric', month: 'long' })
  const left = due.signins === 1 ? '1 sign-in left' : `${due.signins} sign-ins left`
  return (
    <Dialog open={open} title="Two-factor required" onClose={close}>
      <div className="stack">
        <p>{left} · until {until}</p>
        <div className="actions">
          <Button onClick={close}>Later</Button>
          <Button kind="primary" onClick={() => { close(); navigate('/settings/security') }}>Set up</Button>
        </div>
      </div>
    </Dialog>
  )
}

// An upload from a link drawn small: its bar and its state in words,
// and the question before it is stopped, shared by the link dialog and
// Files' transfers panel (so the panel does not bring the dialog with it).
import { Button, Dialog, ErrorText, useAction } from '../../ui/ui'
import { size } from './paths'
import { cancelLink, linkActive, linkName, type LinkUpload } from './links'

type Up = LinkUpload

/** How far along an upload is, in percent (a full bar once ended); null while it cannot be told. */
export function percent(u: Up): number | null {
  if (!linkActive(u)) return 100
  return u.total > 0 ? Math.min(100, Math.round((u.received / u.total) * 100)) : null
}

/** An upload's bar. */
export function Bar({ u, className = 'lk-bar' }: { u: Up; className?: string }) {
  const p = percent(u)
  return <span className={`${className}${p === null ? ' unknown' : ''}`}><span style={p === null ? undefined : { width: `${p}%` }} /></span>
}

/** An upload's state as words: its bytes while it runs, then how it ended. */
export function stateWords(u: Up): string {
  switch (u.state) {
    case 'queued': return 'Waiting'
    case 'cancelling': return 'Stopping'
    case 'cancelled': return 'Stopped'
    case 'done': return `Done · ${size(u.received)}`
    case 'failed': return u.error || 'Failed'
  }
  const got = u.total > 0 ? `${size(u.received)} of ${size(u.total)}` : size(u.received)
  return [got, u.speed ? `${size(u.speed)}/s` : '', u.eta ? left(u.eta) : ''].filter(Boolean).join(' · ')
}

/** Time left in words: "40 s left", "3 min left", "2 h 5 min left". */
function left(s: number): string {
  if (s < 60) return `${s} s left`
  if (s < 3600) return `${Math.round(s / 60)} min left`
  return `${Math.floor(s / 3600)} h ${Math.round((s % 3600) / 60)} min left`
}

/** StopQuestion asks before a download is stopped (u: the one asked
 *  about, null when closed). Its answers say what each does, Keep
 *  downloading and Stop download, never a "Cancel" that could be read as
 *  either; Stop download cancels the job on the server, which removes
 *  what it received. */
export function StopQuestion({ u, onClose }: { u: Up | null; onClose: () => void }) {
  const stop = useAction(async () => {
    if (u) await cancelLink(u.id)
    onClose()
  })
  return (
    <Dialog open={u !== null} title="Stop download" onClose={onClose}>
      {u && <p>Stop downloading {linkName(u)}?</p>}
      <ErrorText error={stop.error} />
      <div className="actions">
        <Button onClick={onClose} autoFocus>Keep downloading</Button>
        <Button kind="danger" busy={stop.busy} onClick={() => void stop.run()}>Stop download</Button>
      </div>
    </Dialog>
  )
}

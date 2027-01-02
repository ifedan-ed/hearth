// Waiting stands where a list or a screen will be: loading, and when its
// first read failed, what went wrong with Try again. Without it a screen
// that only says Loading does so for ever.
import { ApiError, lost } from '../api/client'
import { useRetryOnline } from '../lib/online'
import { Icon } from './icons'
import { Button, Loading, useAction } from './ui'

export function Waiting({ error, retry }: { error: unknown; retry: () => Promise<unknown> }) {
  return error ? <NotNow error={error} retry={retry} /> : <Loading />
}

// NotNow says so, until Try again brings it. A refusal has the server's
// words, and so has a service behind Hearth that did not answer ("Hearth
// Mail does not answer"); a fault of Hearth's own (code error) has none.
export function NotNow({ error, retry }: { error?: unknown; retry: () => Promise<unknown> }) {
  const again = useAction(retry)
  useRetryOnline(error, () => void again.run())
  const said = error instanceof ApiError && (error.status >= 400 && error.status < 500 || !['error', 'internal'].includes(error.code))
  return (
    <div className="empty" role="alert">
      <Icon name="info" size={32} />
      <p>{said ? error.message : lost(error) ? 'No connection' : 'Hearth could not load this just now'}</p>
      <Button busy={again.busy} onClick={() => void again.run()}>Try again</Button>
    </div>
  )
}

// NotSetUp stands on an Administration page whose service this server does
// not have: that it is not set up, and by which server settings it is, as
// Administration, Apps says it.
export function NotSetUp({ text, settings }: { text: string; settings: string }) {
  return <p className="muted">{text}<br />Server settings: <code>{settings}</code></p>
}

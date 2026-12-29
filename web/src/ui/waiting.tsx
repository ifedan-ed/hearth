// Waiting stands where a list or a screen will be: loading, and when its
// first read failed, what went wrong with Try again. Without it a screen
// that only says Loading does so for ever.
import { ApiError } from '../api/client'
import { Button, Empty, Loading, useAction } from './ui'

export function Waiting({ error, retry }: { error: unknown; retry: () => Promise<unknown> }) {
  return error ? <NotNow error={error} retry={retry} /> : <Loading />
}

// NotNow says so, until Try again brings it. A refusal has the server's words.
export function NotNow({ error, retry }: { error?: unknown; retry: () => Promise<unknown> }) {
  const again = useAction(retry)
  const refusal = error instanceof ApiError && error.status >= 400 && error.status < 500
  return (
    <Empty icon="info" text={refusal ? error.message : 'Hearth could not load this just now'}>
      <Button busy={again.busy} onClick={() => void again.run()}>Try again</Button>
    </Empty>
  )
}

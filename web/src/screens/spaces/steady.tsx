// A server that is restarting answers 503 for a few seconds, and a phone
// drops its connection for as long: neither says anything about a space or
// a file. A screen's first read is asked again quietly (steady), then the
// screen offers Try again (NotNow); only a real refusal (refused) says that
// something is not there or not theirs.
import { ApiError } from '../../api/client'
import { Button, Empty, useAction } from '../../ui/ui'

// refused: the server's own answer about this person and this thing.
export const refused = (e: unknown) => e instanceof ApiError && (e.status === 404 || e.status === 403)

// passing: worth asking again (a restart, a proxy with nobody behind it, a
// lost connection, which fetch reports as a TypeError).
const passing = (e: unknown) => e instanceof ApiError ? [0, 502, 503, 504].includes(e.status) : e instanceof TypeError

const waits = [400, 1000, 2000, 4000]

// steady is a read that outlives a brief restart. Reads only: a change that
// got no answer may have been made.
export async function steady<T>(load: () => Promise<T>): Promise<T> {
  for (const wait of waits) {
    try {
      return await load()
    } catch (e) {
      if (!passing(e)) throw e
      await new Promise((done) => setTimeout(done, wait))
    }
  }
  return load()
}

// NotNow stands where the screen would, until Try again brings it.
export function NotNow({ retry }: { retry: () => Promise<unknown> }) {
  const again = useAction(retry)
  return (
    <Empty icon="info" text="Hearth could not load this just now">
      <Button busy={again.busy} onClick={() => void again.run()}>Try again</Button>
    </Empty>
  )
}

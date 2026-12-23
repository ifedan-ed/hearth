// Save to archive, in the web clipper's tab: sends the clipped page's
// address to the person's own page archive. A chunk of its own, which asks
// by itself whether there is an archive connected, so neither Notes nor the
// clipper carries any of it (Notes' first use is at its ceiling:
// web/size-budget.json).
import { useState } from 'react'
import { useData } from '../../lib/data'
import { Button, ErrorText, useAction } from '../../ui/ui'
import { savedApi } from './api'

export default function ToArchive({ url }: { url: string }) {
  const { data } = useData(() => savedApi.status())
  const [sent, setSent] = useState(false)
  const send = useAction(async () => {
    await savedApi.add(url)
    setSent(true)
  })
  if (!data?.connected) return null
  return (
    <>
      <ErrorText error={send.error} />
      <Button icon="archive" busy={send.busy} disabled={sent} onClick={() => void send.run()}>{sent ? 'Sent to the archive' : 'Save to archive'}</Button>
    </>
  )
}

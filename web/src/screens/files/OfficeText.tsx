// An office document where Office does not open it: its words, taken out
// by the server (GET /files/text), and why it is not drawn. Its own
// chunk, for the viewer.
import { api, type Schemas } from '../../api/client'
import { currentBoot, offered } from '../../lib/boot'
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { Loading } from '../../ui/ui'
import type { Item } from './fapi'
import type { ReactNode } from 'react'

/** none is what stands there when the document has no words to show. */
export function OfficeText({ item, none }: { item: Item; none: ReactNode }) {
  const { data, error } = useData(() => api<Schemas['FileTextOutputBody']>('GET', `/files/text?path=${encodeURIComponent(item.path)}`))
  const boot = currentBoot()
  if (!data && !error) return <Loading />
  return (
    <div className="viewer-office">
      {!offered('office') ? <p role="status">Office is turned off on this server</p> : !boot?.office?.setUp && (
        <p role="status">Office is not set up{boot?.user?.isAdmin && <> <Link className="btn" href="/admin/office">Set up Office</Link></>}</p>
      )}
      {data ? <pre className="viewer-text" tabIndex={0} aria-label={`Text of ${item.name}`} dir="auto">{data.text}</pre> : none}
    </div>
  )
}

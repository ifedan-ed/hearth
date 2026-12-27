// The Signatures section of a PDF's details in Files: sign it, send it for
// signing, and the signatures already in it, checked.
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { ErrorText, Loading } from '../../ui/ui'
import type { Item } from '../files/fapi'
import { mayRequest, maySign, requestHref } from './request'
import { sapi } from './sapi'
import { Signatures } from './Verify'
import './signing.css'

export function SignaturesSection({ item }: { item: Item }) {
  const { data, error } = useData(() => sapi.verify(item.id), [item.id, item.etag])
  return (
    <div className="stack sign-tab">
      <div className="row wrap">
        {maySign(item) && <Link href={`/pdf/signing/sign?file=${item.id}`} className="btn btn-primary">Sign</Link>}
        {mayRequest(item) && <Link href={requestHref(item.id)} className="btn btn-secondary">Request signatures</Link>}
      </div>
      <ErrorText error={error} />
      {!data && !error && <Loading />}
      {data && <Signatures v={data} />}
      {data && data.signatures.length > 0 && <Link href={`/pdf/signing/verify?file=${item.id}`} className="small">Open the full check</Link>}
    </div>
  )
}

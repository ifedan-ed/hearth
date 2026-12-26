// Needs my signature (shown inside Files): the signing requests sent to
// the person that wait for them, then their own PDFs with an empty
// signature field or a place to sign (from the analysis of each file).
// Shared files are not listed: what others share is theirs to ask for,
// through a request.
import { useData } from '../../lib/data'
import { ago, when } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { ErrorText, Loading } from '../../ui/ui'
import { FlatRows, Head } from '../files/Lists'
import { needsApi } from './needs'

export default function ToSign() {
  const { data, error, reload } = useData(() => needsApi.toSign())
  useUsable(data !== null || error !== null)
  return (
    <div className="files-main">
      <Head title="Needs my signature" />
      <ErrorText error={error} />
      {!data && !error && <Loading />}
      {data && (data.requests ?? []).length > 0 && (
        <div className="flist" role="list" aria-label="Signing requests">
          {data.requests.map((r) => (
            <div key={r.requestId} role="listitem" className="frow">
              <span className="ficon pdf"><Icon name="sign" /></span>
              <span className="fname" style={{ flexDirection: 'column', alignItems: 'flex-start', gap: 0 }}>
                <a href={r.link}>{r.name}</a>
                <span className="flat-path">{r.from}</span>
              </span>
              <span className="fmeta c-size" />
              <span className="fmeta c-date" title={r.sentAt ? when(r.sentAt) : undefined}>{r.sentAt ? ago(r.sentAt) : ''}</span>
              <span /><span />
            </div>
          ))}
        </div>
      )}
      {data && ((data.files ?? []).length > 0 || !(data.requests ?? []).length) && <FlatRows title="Needs my signature" items={data.files ?? []} empty="Nothing waits for your signature" reload={() => void reload()} />}
    </div>
  )
}

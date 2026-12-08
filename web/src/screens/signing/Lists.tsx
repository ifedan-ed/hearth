// The two lists: requests one is asked to sign (To sign), and requests one
// sent (Sent), each with its state at a glance.
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Badge, Empty, ErrorText, Loading, Page } from '../../ui/ui'
import { sapi, statusWords, type Request } from './sapi'

const when = (s?: string | null) => (s ? new Date(s).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' }) : '')

export function Inbox() {
  const { data, error } = useData(() => sapi.inbox())
  useUsable(data !== null || error !== null)
  return (
    <Page title="To sign">
      <ErrorText error={error} />
      {!data && !error && <Loading />}
      {data?.length === 0 && <Empty icon="inbox" text="Nothing to sign. Requests sent to you appear here." />}
      {!!data?.length && (
        <ul className="sign-list">
          {data.map((it) => (
            <li key={it.requestId}>
              <a href={it.link} className="sign-row">
                <span className="sign-row-main">
                  <strong>{it.name}</strong>
                  <span className="muted">From {it.from} · {when(it.sentAt)}</span>
                </span>
                <Badge tone={it.mine === 'pending' && it.status === 'active' ? 'accent' : it.mine === 'signed' ? 'ok' : 'neutral'}>
                  {it.status === 'active' ? statusWords[it.mine] : statusWords[it.status]}
                </Badge>
              </a>
            </li>
          ))}
        </ul>
      )}
    </Page>
  )
}

// progress is "2 of 3 signed".
// How far a request is: signed of all, and the placeholders not named.
const progress = (r: Request) => {
  const all = r.signers ?? []
  const open = all.filter((s) => s.status === 'unassigned').length
  return `${all.filter((s) => s.status === 'signed').length} of ${all.length} signed` + (open ? ` · ${open} not assigned yet` : '')
}

export function Sent() {
  const { data, error } = useData(() => sapi.sent())
  useUsable(data !== null || error !== null)
  return (
    <Page title="Sent" action={<Link href="/pdf/signing/new" className="btn btn-primary">Request signatures</Link>}>
      <ErrorText error={error} />
      {!data && !error && <Loading />}
      {data?.length === 0 && (
        <Empty icon="send" text="You have not sent anything for signing yet.">
          <Link href="/pdf/signing/new" className="btn btn-primary">Request signatures</Link>
        </Empty>
      )}
      {!!data?.length && (
        <ul className="sign-list">
          {data.map((r) => (
            <li key={r.id}>
              <Link href={`/pdf/signing/requests/${r.id}`} className="sign-row">
                <span className="sign-row-main">
                  <strong>{r.name}</strong>
                  <span className="muted">{when(r.sentAt ?? r.createdAt)} · {progress(r)}</span>
                </span>
                <Badge tone={r.status === 'completed' ? 'ok' : r.status === 'active' ? 'accent' : 'warn'}>{statusWords[r.status]}</Badge>
              </Link>
            </li>
          ))}
        </ul>
      )}
    </Page>
  )
}

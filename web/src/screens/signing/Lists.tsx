// The two lists: requests one is asked to sign (To sign), and requests one
// sent (Sent), each with its state at a glance. Sent starts with one's
// drafts (requests being prepared, draftsave.ts), each opened again as it
// was left or deleted from here.
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { ask, Badge, Button, Empty, ErrorText, IconButton, Loading, Page, useAction } from '../../ui/ui'
import type { Schemas } from '../../api/client'
import { sapi, statusWords, type Draft, type Request } from './sapi'

const when = (s?: string | null) => (s ? new Date(s).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' }) : '')

export function Inbox() {
  const { data, error } = useData(() => sapi.inbox(), [], 'signing:inbox')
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
  const { data: sent, error, reload } = useData(() => Promise.all([sapi.drafts(), sapi.sent()]), [], 'signing:sent')
  useUsable(sent !== null || error !== null)
  const drafts = sent?.[0], data = sent?.[1].requests, others = sent?.[1].onYourFiles
  const drop = useAction(async (d: Draft) => {
    if (!(await ask(`Delete the draft for ${d.name}?`, 'Delete'))) return
    await sapi.removeDraft(d.id)
    await reload()
  })
  const stop = useAction(async (r: Schemas['RequestOnFile']) => {
    if (!(await ask(`Cancel ${r.sender}’s request? Nobody can sign it after this.`, 'Cancel request'))) return
    await sapi.cancel(r.id)
    await reload()
  })
  return (
    <Page title="Sent" action={<Link href="/pdf/signing/new" className="btn btn-primary">Request signatures</Link>}>
      <ErrorText error={error ?? drop.error ?? stop.error} />
      {!data && !error && <Loading />}
      {!!drafts?.length && (
        <ul className="sign-list" aria-label="Drafts">
          {drafts.map((d) => (
            <li key={d.id} className="sign-draft">
              <Link href={`/pdf/signing/new?draft=${d.id}`} className="sign-row">
                <span className="sign-row-main">
                  <strong>{d.name}</strong>
                  <span className="muted">{when(d.updatedAt)}</span>
                </span>
                <Badge>{statusWords.draft}</Badge>
              </Link>
              <IconButton icon="trash" label={`Delete the draft for ${d.name}`} onClick={() => void drop.run(d)} />
            </li>
          ))}
        </ul>
      )}
      {!!others?.length && (
        <section aria-label="Sent by others for your files">
          <h2>Sent by others for your files</h2>
          <ul className="sign-list">
            {others.map((r) => (
              <li key={r.id} className="sign-draft">
                <span className="sign-row">
                  <span className="sign-row-main">
                    <strong>{r.file}</strong>
                    <span className="muted">{r.sender} · {when(r.sentAt)} · {r.signed} of {r.signers} signed</span>
                  </span>
                </span>
                <Button busy={stop.busy} aria-label={`Cancel ${r.sender}’s request for ${r.file}`} onClick={() => void stop.run(r)}>Cancel</Button>
              </li>
            ))}
          </ul>
        </section>
      )}
      {data?.length === 0 && !drafts?.length && !others?.length && (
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

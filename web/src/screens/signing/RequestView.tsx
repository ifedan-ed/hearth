// One sent request: its signers and where each stands (their identity
// check and its result, their agreement to sign electronically, a request
// for paper; the link to pass on when mail cannot reach someone), what to
// do with it (remind, cancel, the signed document, the signing
// certificate, the production statement, a legal hold, delete), and the
// audit trail with its hash chain checked, every event with its time,
// address and document hashes.
import { useData } from '../../lib/data'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { ask, Badge, Button, Copy, ErrorText, Loading, Page, toast, useAction } from '../../ui/ui'
import { parent, routeOf } from '../files/paths'
import { requestDocURL, requestRecordURL, sapi, statementURL, statusWords, verifyWords, type Request } from './sapi'

const at = (s?: string | null) => (s ? new Date(s).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' }) : '')
const short = (h?: string) => (h ? h.slice(0, 12) + '…' : '')

const eventWords: Record<string, string> = {
  created: 'Created', sent: 'Sent', viewed: 'Opened', signed: 'Signed', declined: 'Declined', reminded: 'Reminded',
  cancelled: 'Cancelled', expired: 'Expired', completed: 'Completed', code_sent: 'Code sent', verified: 'Identity confirmed',
  verify_failed: 'Wrong code', consented: 'Agreed to sign electronically', paper_requested: 'Asked for paper',
  document_viewed: 'Opened the document', sealed: 'Sealed', copy_sent: 'Copy mailed', copy_saved: 'Copy saved',
  downloaded: 'Downloaded', archive_renewed: 'Archive timestamp renewed', legal_hold: 'Legal hold',
}

export default function RequestView({ id }: { id: number }) {
  const { data: r, error, setData } = useData(() => sapi.request(id), [id])
  useUsable(r !== null || error !== null)
  const act = useAction(async (what: 'remind' | 'cancel' | 'remove' | 'hold') => {
    if (what === 'hold') {
      setData(await sapi.hold(id, !r!.legalHold))
    } else if (what === 'remind') {
      setData(await sapi.remind(id))
      toast('Reminder sent')
    } else if (what === 'cancel') {
      if (!(await ask('Cancel this request? Nobody can sign it after this.', 'Cancel request'))) return
      setData(await sapi.cancel(id))
    } else {
      if (!(await ask('Delete this request and its trail? The signed files in Files stay.', 'Delete'))) return
      await sapi.remove(id)
      navigate('/pdf/signing/sent')
    }
  })
  if (error) return <Page title="Request"><ErrorText error={error} /></Page>
  if (!r) return <Loading />
  return (
    <Page title={r.name} back={<Link href="/pdf/signing/sent" className="icon-btn" aria-label="Back to Sent">‹</Link>}>
      <div className="stack sign-request">
        <div className="row wrap">
          <Badge tone={r.status === 'completed' ? 'ok' : r.status === 'active' ? 'accent' : 'warn'}>{statusWords[r.status]}</Badge>
          <span className="muted">{r.ordered ? 'One after another' : 'All at once'}</span>
          {r.expiresAt && <span className="muted">Closes {at(r.expiresAt)}</span>}
          {r.legalHold && <Badge tone="warn">Legal hold</Badge>}
        </div>
        {r.message && <p className="sign-message">{r.message}</p>}
        <div className="row wrap">
          <a className="btn btn-secondary" href={requestDocURL(r.id)} download>Download</a>
          {r.record && <a className="btn btn-secondary" href={requestRecordURL(r.id)} download>Signing certificate</a>}
          {r.status !== 'active' && <a className="btn btn-secondary" href={statementURL(r.id)} download>How it was produced</a>}
          {r.status === 'active' && <Button busy={act.busy} onClick={() => void act.run('remind')}>Remind</Button>}
          {r.status === 'active' && <Button busy={act.busy} onClick={() => void act.run('cancel')}>Cancel request</Button>}
          <Button busy={act.busy} onClick={() => void act.run('hold')}>{r.legalHold ? 'Release hold' : 'Legal hold'}</Button>
          {r.status !== 'active' && !r.legalHold && <Button busy={act.busy} onClick={() => void act.run('remove')}>Delete</Button>}
        </div>
        {r.resultPath && <ResultLinks r={r} />}
        <ErrorText error={act.error} />
        <h2>Signers</h2>
        <ul className="sign-signers">
          {(r.signers ?? []).map((s) => (
            <li key={s.id}>
              <div className="sign-row-main">
                <strong>{s.position}. {s.name}</strong>
                <span className="muted">{s.email || 'Hearth account'}{s.signedAt ? ` · signed ${at(s.signedAt)}` : ''}</span>
                <span className="muted small">{verifyWords[s.verify]}{s.verifiedAt ? ` · ${s.verified}` : ''}{s.consentedAt ? ` · agreed ${at(s.consentedAt)}` : ''}</span>
                {s.paperRequestedAt && <span className="muted small">Asked for paper {at(s.paperRequestedAt)}</span>}
                {s.declinedReason && <span className="muted">“{s.declinedReason}”</span>}
              </div>
              <Badge tone={s.status === 'signed' ? 'ok' : s.status === 'pending' ? 'accent' : s.status === 'declined' ? 'warn' : 'neutral'}>{statusWords[s.status]}</Badge>
              {s.link && <Copy value={s.link} label={`Signing link for ${s.name}`} />}
            </li>
          ))}
        </ul>
        <div className="row between wrap">
          <h2>Audit trail</h2>
          <Badge tone={r.trail.intact ? 'ok' : 'warn'}>{r.trail.intact ? 'Hash chain intact' : 'Hash chain broken'}</Badge>
        </div>
        {!r.trail.intact && <p className="error-text">{r.trail.broken}</p>}
        {r.archive && r.archiveDue && <p className="muted small">Sealed and timestamped. Archive timestamp renewed by {at(r.archiveDue)}.</p>}
        <ol className="sign-trail">
          {(r.events ?? []).map((e, i) => (
            <li key={i}>
              <div><strong>{eventWords[e.kind] ?? e.kind}</strong> · {e.actor} <span className="muted">· {at(e.at)}</span></div>
              {(e.ip || e.userAgent) && <div className="muted small">From {e.ip} {e.userAgent}</div>}
              {e.sha256After && <div className="muted small mono" title={`${e.sha256Before} → ${e.sha256After}`}>SHA-256 {short(e.sha256Before)} → {short(e.sha256After)}</div>}
              {e.detail && <div className="muted small sign-detail">{e.detail}</div>}
            </li>
          ))}
        </ol>
      </div>
    </Page>
  )
}

function ResultLinks({ r }: { r: Request }) {
  return (
    <div className="sign-result">
      <span>Saved in Files:</span>
      <Link href={routeOf(parent(r.resultPath!))}>{r.resultPath}</Link>
      {r.certificatePath && <Link href={routeOf(parent(r.certificatePath))}>{r.certificatePath}</Link>}
    </div>
  )
}

// Verify: every signature in a PDF, checked: whether the document is
// unchanged since, who signed and with what certificate, when (the
// timestamp authority's word, where there is one), the PAdES level, and
// whether the file carries the data to verify it for years; and, for a
// Hearth signing certificate, the audit trail attached to it, its hash
// chain checked.
import { useData } from '../../lib/data'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { NoAccess } from '../../shell/noaccess'
import { Badge, Button, Empty, Loading, Page } from '../../ui/ui'
import { BackButton } from '../../ui/BackButton'
import { PdfPicker } from './Picker'
import { sapi, type Verification } from './sapi'

const verdict: Record<string, { tone: 'ok' | 'warn' | 'neutral'; words: string }> = {
  valid: { tone: 'ok', words: 'Valid' },
  unknown: { tone: 'neutral', words: 'Intact, signer not trusted here' },
  invalid: { tone: 'warn', words: 'Not valid' },
}

export default function Verify({ file }: { file: number }) {
  if (!file) {
    return (
      <Page title="Verify">
        <PdfPicker title="Choose a signed PDF to check." onPick={(it) => navigate(`/pdf/signing/verify?file=${it.id}`)} />
      </Page>
    )
  }
  return <Report file={file} />
}

function Report({ file }: { file: number }) {
  const { data, error } = useData(() => sapi.verify(file), [file])
  useUsable(data !== null || error !== null)
  if (error) return <NoAccess what="file" error={error} />
  return (
    <Page title={data ? `Signatures in ${data.name}` : 'Verify'} back={<BackButton parent="/pdf/signing/verify" />} action={<Button onClick={() => navigate('/pdf/signing/verify')}>Another file</Button>}>
      {!data && <Loading />}
      {data && <Signatures v={data} />}
    </Page>
  )
}

// pdfDate shows a PDF date (D:20261124084931+01'00') as a local date and
// time; anything else as it is.
function pdfDate(d: string): string {
  const m = /^D:(\d{4})(\d{2})(\d{2})(\d{2})(\d{2})(\d{2})(Z|([+-])(\d{2})'?(\d{2})'?)?/.exec(d)
  if (!m) return d
  const zone = !m[7] || m[7] === 'Z' ? 'Z' : `${m[8]}${m[9]}:${m[10]}`
  const t = new Date(`${m[1]}-${m[2]}-${m[3]}T${m[4]}:${m[5]}:${m[6]}${zone}`)
  return isNaN(t.getTime()) ? d : t.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'medium' })
}

export function Signatures({ v }: { v: Verification }) {
  if (v.signatures.length === 0) return <Empty icon="pencil" text="This PDF has no signatures." />
  return (
    <div className="stack">
      {v.trail && (
        <div className="card stack sign-trail-check">
          <div className="row between wrap">
            <strong>Audit trail of request {v.trail.request}</strong>
            <Badge tone={v.trail.intact ? 'ok' : 'warn'}>{v.trail.intact ? 'Hash chain intact' : 'Hash chain broken'}</Badge>
          </div>
          <dl className="sign-cert">
            <dt>Document</dt><dd>{v.trail.document}</dd>
            {v.trail.signedSha256 && <><dt>Signed SHA-256</dt><dd className="mono">{v.trail.signedSha256}</dd></>}
            <dt>Events</dt><dd>{v.trail.events}</dd>
            <dt>Head</dt><dd className="mono">{v.trail.head}</dd>
            <dt>Kept by</dt><dd>{v.trail.origin}</dd>
          </dl>
          {v.trail.broken && <p className="error-text">{v.trail.broken}</p>}
        </div>
      )}
      {v.trailUnread && <p className="muted">The audit trail could not be checked: this PDF has too many attachments to look through. The signatures below were checked.</p>}
      <p className="muted">
        {v.signatures.length === 1 ? 'One signature.' : `${v.signatures.length} signatures.`}{' '}
        {v.ltv ? `The file carries its validation data (${v.ltvData.certs} certificates, ${v.ltvData.crls} revocation lists, ${v.ltvData.ocsps} OCSP answers).` : 'The file carries no validation data of its own.'}{' '}
        Trusted: {v.trust}.
      </p>
      <ul className="sign-verify">
        {v.signatures.map((s) => {
          const vd = verdict[s.status] ?? verdict.invalid
          return (
            <li key={s.field + s.revision} className="card stack">
              <div className="row between wrap">
                <strong>{s.docTimestamp ? 'Document timestamp' : s.signer || s.field}</strong>
                <span className="row"><Badge tone={vd.tone}>{vd.words}</Badge><Badge>{s.level}</Badge></span>
              </div>
              <p>{s.summary}</p>
              <dl className="sign-cert">
                {s.certificate && <><dt>Certificate</dt><dd>{s.certificate.subject}</dd><dt>Issued by</dt><dd>{s.certificate.issuer}</dd></>}
                {s.timestampTime && <><dt>Timestamp</dt><dd>{s.timestampTime}</dd></>}
                {s.timestamp && !s.timestampTime && <><dt>Timestamp</dt><dd>From an authority not on the trust list</dd></>}
                {s.date && <><dt>Signer's clock</dt><dd>{pdfDate(s.date)}</dd></>}
                {s.reason && <><dt>Reason</dt><dd>{s.reason}</dd></>}
                <dt>Changes since</dt><dd>{s.modification === 'none' ? 'None' : s.modification === 'allowed' ? 'Only allowed ones (form filling, later signatures, validation data)' : 'Changes not allowed by the signature'}</dd>
              </dl>
              {s.details.length > 0 && (
                <details>
                  <summary>Details</summary>
                  <ul className="small">{s.details.map((d, i) => <li key={i}>{d}</li>)}</ul>
                  {s.chain.length > 0 && <p className="small muted">Chain: {s.chain.map((c) => c.name).join(' → ')}</p>}
                </details>
              )}
            </li>
          )
        })}
      </ul>
    </div>
  )
}

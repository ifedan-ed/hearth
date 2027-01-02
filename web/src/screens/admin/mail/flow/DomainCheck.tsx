// Domain check: will others accept a domain's mail. One press asks; each
// point has a verdict, and where one is wrong the DNS records to set.
import { useState } from 'react'
import { api, type Schemas } from '../../../../api/client'
import { Copy } from '../../../../ui/copy'
import { Badge, Button, ErrorText, useAction } from '../../../../ui/ui'
import type { Domain } from '../parts'
import { when } from './format'

type Check = Schemas['DomainCheck']
type Point = Schemas['CheckPoint']

const POINT: Record<Point['point'], string> = {
  mx: 'Mail server (MX)', spf: 'Allowed senders (SPF)', dkim: 'Signature (DKIM)', dmarc: 'Policy (DMARC)', reverse: 'Reverse name',
  certificate: 'Certificate', mtasts: 'Encrypted delivery (MTA-STS)', autoconfig: 'Settings for mail programs', blocklists: 'Block lists',
}
const VERDICT: Record<Point['verdict'], { text: string; tone: 'neutral' | 'ok' | 'warn' | 'accent' }> = {
  ok: { text: 'Good', tone: 'ok' }, warn: { text: 'Could be better', tone: 'accent' }, bad: { text: 'Wrong', tone: 'warn' }, unknown: { text: 'Not known', tone: 'neutral' },
}

export function DomainCheck({ domains }: { domains: Domain[] }) {
  const [id, setId] = useState(() => (domains.find((d) => d.hearth) ?? domains[0])?.id ?? '')
  const [check, setCheck] = useState<Check | null>(null)
  const run = useAction(async () => {
    setCheck(null)
    setCheck(await api<Check>('POST', `/admin/mail/domains/${id}/check`))
  })
  return (
    <>
      <div className="toolbar mailadm-toolbar">
        <select aria-label="Domain" value={id} onChange={(e) => { setId(e.target.value); setCheck(null) }}>
          {domains.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
        </select>
        <Button kind="primary" icon="check" busy={run.busy} disabled={!id} onClick={() => void run.run()}>Check now</Button>
      </div>
      <ErrorText error={run.error} />
      {check && (
        <section className="stack" aria-label={`Check of ${check.domain}`}>
          <ul className="mailflow-rows">
            {(check.points ?? []).map((p) => <PointRow key={p.point} p={p} />)}
          </ul>
          {check.serverAt && <p className="mailadm-unowned">{`Block lists, reverse name and certificate as of ${when(check.serverAt)}`}</p>}
        </section>
      )}
    </>
  )
}

function PointRow({ p }: { p: Point }) {
  return (
    <li aria-label={POINT[p.point]}>
      <div className="mailflow-row-head"><span className="list-title">{POINT[p.point]}</span><Badge tone={VERDICT[p.verdict].tone}>{VERDICT[p.verdict].text}</Badge></div>
      <span className="mailflow-answer">{p.text}</span>
      {(p.lists ?? []).map((l) => (
        <span key={l.list + l.what}>
          {l.lookup ? <a href={l.lookup} target="_blank" rel="noreferrer">{l.list}</a> : l.list}{`: ${[l.what, l.meaning].filter(Boolean).join(', ')}`}
        </span>
      ))}
      {(p.set ?? []).length > 0 && (
        <ul className="mailadm-records" aria-label="Records to set">
          {(p.set ?? []).map((r) => (
            <li key={r.type + r.name + r.value}>
              <div className="mailadm-record-head"><Badge>{r.type}</Badge><span className="mailadm-record-name">{r.name}</span></div>
              <Copy value={r.value} label={`${r.type} ${r.name}`} />
            </li>
          ))}
        </ul>
      )}
    </li>
  )
}

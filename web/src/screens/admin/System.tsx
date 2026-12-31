// Administration, System (internal/sysinfo; docs/design.md, "System"):
// the server, Hearth's processes, the database and Valkey, the job lanes,
// the services Hearth relies on and the people, with the last hour as
// small lines. It reads the page every 10 s while it is open and seen,
// and not at all otherwise: the interval ends when the section closes,
// and a hidden tab skips its turns and reads once when shown again.
import { useEffect, type ReactNode } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Badge, ErrorText } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { Sparkline } from '../../ui/sparkline'
import { size } from '../files/paths'
import './system.css'

// Mail server and Meetings come in this chunk too (screens/admin/sections.ts).
export { MailServer } from './MailServer'
export { Meetings } from './Meetings'

type Overview = Schemas['SystemOverview']
type ProcessView = Schemas['SystemProcessView']

// The page's pace: the processes sample themselves as often.
const EVERY = 10_000

export function System() {
  const { data, error, reload } = useData(() => api<Overview>('GET', '/admin/system'))
  useUsable(data !== null || error !== null)
  useEffect(() => {
    const tick = () => { if (document.visibilityState === 'visible') void reload() }
    const t = setInterval(tick, EVERY)
    document.addEventListener('visibilitychange', tick)
    return () => { clearInterval(t); document.removeEventListener('visibilitychange', tick) }
  }, [reload])
  if (!data) return <Waiting error={error} retry={reload} />
  return (
    <div className="stack sys">
      <div className="sys-head">
        <span className="muted small">{`Updated ${new Date(data.at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })}`}</span>
        {data.grafana && <a className="card-link" href={data.grafana} target="_blank" rel="noopener noreferrer">Grafana</a>}
      </div>
      <ErrorText error={error} />
      <div className="cards sys-cards">
        <Server o={data} />
        {data.processes.map((p) => <Process key={`${p.sample.role}:${p.sample.host}`} p={p} several={data.processes.filter((q) => q.sample.role === p.sample.role).length > 1} />)}
        <Data o={data} />
        <Lanes o={data} />
        <Services o={data} />
        <People o={data} />
      </div>
    </div>
  )
}

// Row is one figure: its name, its value and, under them, its last hour.
function Row({ label, value, line }: { label: string; value: string; line?: ReactNode }) {
  return (
    <div className="sys-row">
      <span className="sys-label">{label}</span>
      <span className="sys-value">{value}</span>
      {line && <span className="sys-line">{line}</span>}
    </div>
  )
}

function Card({ title, link, children }: { title: string; link?: { href: string; text: string }; children: ReactNode }) {
  return (
    <section className="card sys-card" aria-label={title}>
      <div className="card-head">
        <h2 className="sys-title">{title}</h2>
        {link && <Link className="card-link" href={link.href}>{link.text}</Link>}
      </div>
      {children}
    </section>
  )
}

const num = (n: number) => n.toLocaleString()
const pct = (n: number) => `${n < 10 ? n.toFixed(1).replace(/\.0$/, '') : Math.round(n)} %`
const of = (used: number, total: number) => (total > 0 ? `${size(used)} of ${size(total)}` : size(used))
const rate = (bps: number) => `${size(Math.round(bps))}/s`

// The machine's lines come from the process that has the longest hour.
function longest(o: Overview): ProcessView | undefined {
  return [...o.processes].sort((a, b) => b.history.length - a.history.length)[0]
}

function Server({ o }: { o: Overview }) {
  const m = o.machine
  const h = longest(o)?.history ?? []
  return (
    <Card title="Server">
      {!m ? <p className="muted">No figures yet</p> : (
        <>
          <Row label="Load" value={m.load.map((l) => l.toFixed(2)).join(' · ')} line={<Sparkline values={h.map((p) => p.load)} max={m.cores} label="Load, last hour" />} />
          <Row label="Processors" value={`${pct(m.cpu)} of ${m.cores}`} />
          <Row label="Memory" value={of(m.memory, m.memoryTotal)} />
          <Row label="Swap" value={m.swapTotal ? of(m.swap, m.swapTotal) : 'None'} />
        </>
      )}
      {o.disk && <Row label="Files disk" value={of(o.disk.used, o.disk.total)} />}
    </Card>
  )
}

const ROLES: Record<string, string> = { web: 'Web', jobs: 'Jobs', all: 'Hearth' }

function uptime(since: string, now: string): string {
  const s = Math.max(0, (Date.parse(now) - Date.parse(since)) / 1000)
  if (s < 3600) return `${Math.floor(s / 60)} min`
  if (s < 86400) return `${Math.floor(s / 3600)} h ${Math.floor((s % 3600) / 60)} min`
  return `${Math.floor(s / 86400)} d ${Math.floor((s % 86400) / 3600)} h`
}

function Process({ p, several }: { p: ProcessView; several: boolean }) {
  const s = p.sample
  const h = p.history
  const title = `${ROLES[s.role] ?? s.role}${several ? ` · ${s.host.slice(0, 8)}` : ''}`
  const requests = h.reduce((n, pt) => n + pt.requests, 0)
  const errors = h.reduce((n, pt) => n + pt.errors, 0)
  return (
    <Card title={title}>
      <Row label="Up" value={uptime(s.started, s.at)} />
      <Row label="Build" value={`${s.release.slice(0, 10)} · ${s.go}`} />
      <Row label="Processors" value={s.cores ? `${pct(s.cpu)} of ${s.cores}` : pct(s.cpu)}
        line={<Sparkline values={h.map((pt) => pt.cpu)} max={100} label={`${title} processors, last hour`} />} />
      <Row label="Memory" value={s.memoryLimit ? of(s.memory, s.memoryLimit) : size(s.memory)}
        line={<Sparkline values={h.map((pt) => pt.memory)} max={s.memoryLimit || undefined} label={`${title} memory, last hour`} />} />
      <Row label="Go" value={`${size(s.goMemory)} · ${num(s.goroutines)} goroutines`} />
      <Row label="Network" value={`${rate(s.netIn)} in · ${rate(s.netOut)} out`}
        line={<Sparkline values={h.map((pt) => pt.netIn + pt.netOut)} label={`${title} network, last hour`} />} />
      {s.serves && (
        <>
          <Row label="Requests, last hour" value={num(requests)}
            line={<Sparkline values={h.map((pt) => pt.requests)} label={`${title} requests a minute, last hour`} />} />
          <Row label="Errors, last hour" value={requests ? `${num(errors)} · ${pct((100 * errors) / requests)}` : num(errors)}
            line={errors > 0 ? <Sparkline values={h.map((pt) => pt.errors)} tone="warn" label={`${title} errors a minute, last hour`} /> : undefined} />
        </>
      )}
    </Card>
  )
}

function Data({ o }: { o: Overview }) {
  const d = o.database
  return (
    <Card title="Database">
      <Row label="Size" value={size(d.size)} />
      <Row label="Connections" value={`${num(d.connections)} of ${num(d.maxConnections)}`} />
      {d.slow >= 0 && <Row label="Slow statements" value={num(d.slow)} />}
      <Row label="Search index" value={`${size(d.indexBytes)} · ${num(d.indexDocs)} documents`} />
      <Row label="Valkey" value={o.valkey.max ? of(o.valkey.used, o.valkey.max) : size(o.valkey.used)} />
    </Card>
  )
}

function Lanes({ o }: { o: Overview }) {
  const busy = o.lanes.filter((l) => l.waiting > 0 || l.running > 0 || l.held)
  return (
    <Card title="Background work" link={{ href: '/admin/jobs', text: 'Jobs' }}>
      {busy.length === 0 ? <p className="muted">Idle</p> : (
        <ul className="plain-list sys-list">
          {busy.map((l) => (
            <li key={l.name}>
              <span>{l.name}</span>
              <span className="sys-value">{`${num(l.running)} running · ${num(l.waiting)} waiting`}</span>
              {/* Why its backlog waits: the server's load ("memory 82 %") or the lane's rate. */}
              {l.held && <Badge tone="warn">{`Paused: ${l.held.replace(/^server busy: /, '')}`}</Badge>}
            </li>
          ))}
        </ul>
      )}
    </Card>
  )
}

const STATE: Record<string, { tone: 'ok' | 'warn' | 'neutral'; text: string }> = {
  ok: { tone: 'ok', text: 'Answering' }, down: { tone: 'warn', text: 'Not answering' }, off: { tone: 'neutral', text: 'Off' },
}

function Services({ o }: { o: Overview }) {
  return (
    <Card title="Services">
      <ul className="plain-list sys-list">
        {o.services.map((c) => (
          <li key={c.name} className="sys-service">
            <span className="sys-service-name">
              {c.link ? <Link href={c.link}>{c.name}</Link> : c.name}
              {c.error && <span className="muted small sys-error">{c.error}</span>}
            </span>
            <Badge tone={STATE[c.state].tone}>{STATE[c.state].text}</Badge>
          </li>
        ))}
      </ul>
    </Card>
  )
}

function People({ o }: { o: Overview }) {
  const p = o.people
  const t = o.totals
  return (
    <Card title="People" link={{ href: '/admin/users', text: 'Users' }}>
      <Row label="Active" value={`${num(p.now)} now · ${num(p.day)} in 24 h · ${num(p.week)} in 7 days`} />
      <Row label="Accounts" value={num(t.accounts)} />
      <Row label="Files" value={`${num(t.files)} · ${size(t.storageBytes)}`} />
      <Row label="Shares" value={num(t.shares)} />
      <Row label="Links" value={num(t.links)} />
    </Card>
  )
}

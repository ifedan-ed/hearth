// Home, "Overview": a calm account page. Four figures first (storage,
// files, what is shared, devices), then one bordered panel per section
// with a small table and one link: it answers "is everything in order?".
// The same component is Settings, "Account" (embedded). There it is a
// page about the account, not Home: Settings draws the heading, and
// what belongs to Home stays on Home (Upload, Customize, a new
// account's first steps). The Devices panel is left out too: it lists
// the browsers signed in, which Settings, Sessions lists and manages
// one entry away, so the figure links there instead.
import { lazy, Suspense } from 'react'
import { mdiTune } from '../glyphs'
import { device } from '../../lib/format'
import { Link } from '../../lib/router'
import type { LayoutProps } from '../load'
import { bytes, FileMenus, FirstSteps, fresh, Glyph, isGuest, kindNames, setHomeZone, Slot, UploadButton, useUpload } from '../parts'
import './overview.css'

// A guest's way to a full account, under the rest (Settings, Account).
const Join = lazy(() => import('../../screens/settings/Join'))

export default function OverviewLayout({ boot, data, sections, steps, reload, customize, embedded }: LayoutProps) {
  // Dates and times in the person's Hearth zone (parts.tsx).
  setHomeZone(data.zone)
  const me = boot.user!
  const guest = isGuest(boot)
  const upload = useUpload(reload, !embedded && !guest, data.uploadFolder)
  const isNew = fresh(boot, steps, data)
  const st = data.storage, sh = guest ? undefined : data.sharing, devices = data.devices
  const pct = st && st.limit > 0 ? Math.round((st.used / st.limit) * 100) : null
  const files = st?.kinds.reduce((n, k) => n + k.files, 0) ?? 0
  // A new account sees its first steps and what is already true, not a
  // page of empty panels: only the sections with something in them.
  const has: Record<string, boolean> = { storage: !!st && st.used > 0, activity: !!data.activity?.length, sharing: !!sh?.newest.length, devices: true,
    'upcoming-events': !!data.events?.length, tasks: !!data.tasks?.length, teams: !!data.teams?.length }
  const shown = (isNew ? sections.filter((s) => has[s.id] ?? true) : sections).filter((s) => !(embedded && s.id === 'devices') && !(guest && s.id === 'sharing'))
  return (
    <FileMenus reload={reload}>
    <div className={`hm hmb${embedded ? ' embedded' : ''}`} {...upload.area}>
      <div className="hm-wrap">
        {!embedded && <>
          <header className="hmb-top">
            <div><h1>Overview</h1><p className="hm-sub">{me.displayName || me.username}{me.email ? ` · ${me.email}` : ''}</p></div>
            {!guest && <UploadButton upload={upload} />}
            <button type="button" className="hm-icon-btn" aria-label="Customize" onClick={customize}><Glyph d={mdiTune} /></button>
          </header>
          {upload.field}
          {upload.overlay}
          {isNew && <FirstSteps steps={steps} data={data} title="Set up your account" pick={upload.pick} />}
        </>}
        {/* A figure shows when its section does: hiding Storage hides its figures too. */}
        {(st || sh || devices) && (
          <dl className="hmb-stats" data-surface="card">
            {st && <div><dt>Storage used</dt><dd>{bytes(st.used)}</dd><span className="hm-sub">{pct !== null ? `${pct}% of ${bytes(st.limit)}` : 'No limit'}</span>
              {pct !== null && <div className="hm-bar"><span className={pct >= 90 ? 'hmb-full' : 'hm-seg-pictures'} style={{ width: `${Math.max(pct, 1)}%` }} /></div>}</div>}
            {st && <div><dt>Files</dt><dd>{files.toLocaleString()}</dd><span className="hm-sub">{st.kinds.filter((k) => k.files > 0).slice(0, 2).map((k) => `${k.files.toLocaleString()} ${kindNames[k.kind].toLowerCase()}`).join(' · ') || 'None yet'}</span></div>}
            {sh && <div><dt>Shared by you</dt><dd>{sh.links + sh.people}</dd><span className="hm-sub">{sh.links} public {sh.links === 1 ? 'link' : 'links'} · {sh.people} with people</span></div>}
            {devices && <div><dt>Devices signed in</dt><dd>{devices.length}</dd><span className="hm-sub">This one: {device(devices.find((d) => d.current)?.userAgent ?? '')}</span>
              {embedded && <Link href="/settings/sessions" className="hm-more hmb-stat-link">Manage</Link>}</div>}
          </dl>
        )}
        <div className="hmb-grid"><Slot name="grid" sections={shown} boot={boot} data={data} reload={reload} /></div>
        {embedded && boot.mayJoin && <Suspense fallback={null}><Join boot={boot} /></Suspense>}
      </div>
    </div>
    </FileMenus>
  )
}

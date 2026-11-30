// Typst packages (admins): Hearth's own mirror of Typst Universe
// (internal/typstpkg). The package list is fetched daily by a job, and
// here on demand; each package version is fetched the first time a
// document imports it, its checksum kept, and never replaced. The list
// shows what is mirrored, with sizes and last use, and removes a version
// (fetched again the next time a document needs it).
import { useMemo, useRef, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { ago, when } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import { Button, ErrorText, Field, IconButton, Loading, ask, toast, useAction } from '../../ui/ui'
import { size } from '../files/paths'
import '../settings/settings.css'
import './typstpackages.css'

type View = Schemas['TypstPackagesOutBody']
type Mirrored = Schemas['Mirrored']

export function TypstPackages() {
  const { data, error, reload } = useData(() => api<View>('GET', '/admin/typst/packages'))
  useUsable(data !== null || error !== null)
  const [q, setQ] = useState('')
  const fetchIndex = useAction(async () => {
    await api<View>('POST', '/admin/typst/packages/index')
    await reload()
    toast('Package list fetched')
  })
  const remove = useAction(async (p: Mirrored) => {
    if (!(await ask(`Remove ${p.name} ${p.version}?`, 'Remove'))) return
    await api('DELETE', `/admin/typst/packages/${p.namespace}/${encodeURIComponent(p.name)}/${encodeURIComponent(p.version)}`)
    await reload()
  })
  const shown = useMemo(() => (data?.packages ?? []).filter((p) => !q || p.name.includes(q.toLowerCase())), [data, q])
  if (error) return <ErrorText error={error} />
  if (!data) return <Loading />
  if (!data.on) return <div className="stack"><p className="muted">Packages are off on this server.</p><SharedFonts /></div>
  const total = data.packages.reduce((n, p) => n + p.size, 0)
  return (
    <div className="stack">
      <div className="setting">
        <span className="setting-label">Package list</span>
        <span>{data.index.fetched ? `${data.index.packages} packages, ${data.index.versions} versions · ${ago(data.index.fetched)}` : 'Not fetched yet'}</span>
      </div>
      <div className="setting">
        <span className="setting-label">Mirrored</span>
        <span>{data.packages.length} versions · {size(total)}</span>
      </div>
      <ErrorText error={fetchIndex.error ?? remove.error} />
      <div className="actions">
        <Button icon="refresh" busy={fetchIndex.busy} onClick={() => void fetchIndex.run()}>Fetch the package list</Button>
      </div>
      {data.packages.length > 0 && (
        <>
          <Field label="Find" type="search" value={q} onChange={(e) => setQ(e.target.value)} />
          <ul className="stack ty-pkgs" aria-label="Mirrored packages">
            {shown.map((p) => (
              <li key={`${p.name}@${p.version}`} className="setting">
                <span className="setting-label">{p.name} <span className="muted">{p.version}</span></span>
                <span className="ty-pkg-meta">
                  <span title={`${size(p.unpacked)} unpacked`}>{size(p.size)}</span>
                  <span className="muted" title={when(p.used)}>{ago(p.used)}</span>
                  <IconButton icon="trash" label={`Remove ${p.name} ${p.version}`} onClick={() => void remove.run(p)} />
                </span>
              </li>
            ))}
          </ul>
        </>
      )}
      <SharedFonts />
    </div>
  )
}

// SharedFonts are the fonts for everyone (internal/typst shared.go): every
// document's preview and export can use them, after the bundled set.
function SharedFonts() {
  const { data, reload } = useData(() => api<{ shared: string[] }>('GET', '/typst/fonts'))
  const input = useRef<HTMLInputElement>(null)
  const add = useAction(async (files: FileList | null) => {
    for (const f of Array.from(files ?? [])) {
      await api('PUT', `/admin/typst/fonts/${encodeURIComponent(f.name)}`, undefined, { raw: f, type: 'application/octet-stream' })
    }
    await reload()
  })
  const remove = useAction(async (name: string) => {
    if (!(await ask(`Remove ${name}?`, 'Remove'))) return
    await api('DELETE', `/admin/typst/fonts/${encodeURIComponent(name)}`)
    await reload()
  })
  return (
    <section className="stack" aria-label="Fonts for everyone">
      <h2 className="section-title">Fonts for everyone</h2>
      <ul className="stack ty-pkgs" aria-label="Fonts for everyone">
        {(data?.shared ?? []).map((n) => (
          <li key={n} className="setting">
            <span className="setting-label">{n}</span>
            <IconButton icon="trash" label={`Remove ${n}`} onClick={() => void remove.run(n)} />
          </li>
        ))}
      </ul>
      <ErrorText error={add.error ?? remove.error} />
      <div className="actions">
        <Button icon="upload" busy={add.busy} onClick={() => input.current?.click()}>Add fonts</Button>
        <input ref={input} type="file" accept=".ttf,.otf,.ttc,.otc" multiple hidden onChange={(e) => { void add.run(e.target.files); e.target.value = '' }} />
      </div>
    </section>
  )
}

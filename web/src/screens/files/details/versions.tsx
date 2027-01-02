// The Versions section of a file's details: the current version on top,
// then the kept ones, newest first. Each can be restored, compared with
// the current one (compare.tsx: text and code by line, documents as a
// redline, spreadsheets by cell; pdfcompare.tsx: PDFs side by side
// through the PDF engine), downloaded, or named; a named
// version is never thinned out (files.LabelVersion).
import { lazy, Suspense, useState, type MouseEvent } from 'react'
import { useData } from '../../../lib/data'
import { when } from '../../../lib/format'
import { RowMenu } from '../../../ui/rowmenu'
import { ask, Button, Dialog, ErrorText, IconButton, Loading, toast, useAction } from '../../../ui/ui'
import { Waiting } from '../../../ui/waiting'
import { can, download, filesApi, P, urls, type Item } from '../fapi'
import { kindOf, size } from '../paths'
import { currentBoot } from '../../../lib/boot'
import { type Schemas } from '../../../api/client'

type Version = Schemas['VersionsOutputBody']['versions'][number]

// The comparison's views load only when asked for: PDFs through the PDF
// engine's own (pdfcompare.tsx), everything else read on the server
// (compare.tsx).
const Compare = lazy(() => import('./compare').then((m) => ({ default: m.Compare })))
const PdfVersionCompare = lazy(() => import('./pdfcompare').then((m) => ({ default: m.PdfVersionCompare })))

// COMPARED are the documents the server reads to compare
// (internal/versiondiff over internal/extract): Word, Excel, PowerPoint,
// OpenDocument and web pages; COMPARE_MAX its size limit
// (versiondiff.MaxInput).
const COMPARED = /\.(docx|docm|dotx|xlsx|xlsm|pptx|pptm|odt|ott|ods|odp|html?|xhtml)$/i
const COMPARE_MAX = 40 << 20

// pdfCompared: a PDF, compared by the PDF engine where it runs.
const pdfCompared = (item: Item) => !!currentBoot()?.pdf && (/\.pdf$/i.test(item.name) || item.mime === 'application/pdf')

// comparable: a kind that can be compared, both sides within the limit,
// and not end-to-end encrypted (the server has only sealed bytes of
// those).
function comparable(item: Item, v: Version): boolean {
  const k = kindOf(item.mime)
  return (k === 'text' || k === 'code' || item.mime === 'text/csv' || COMPARED.test(item.name) || pdfCompared(item)) &&
    item.size <= COMPARE_MAX && v.size <= COMPARE_MAX && item.crypt?.mode !== 'e2ee'
}

export function VersionsSection({ item, onChanged }: { item: Item; onChanged: () => void }) {
  const { data, error, reload } = useData(() => filesApi.versions(item.path), [item.path, item.etag])
  const act = useAction(async (fn: () => Promise<unknown>) => {
    await fn()
    await reload()
  })
  const [naming, setNaming] = useState<{ id: number; label: string } | null>(null)
  const [comparing, setComparing] = useState<Version | null>(null)
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; v: Version } | null>(null)
  const mayChange = can(item, P.update)
  const restore = (v: Version) => act.run(async () => {
    if (!(await ask('Make this version the current one?', 'Restore', false))) return
    await filesApi.restoreVersion(item.path, v.id)
    toast('Version restored')
    onChanged()
  })
  const openMenu = (e: MouseEvent, v: Version) => {
    const r = e.currentTarget.getBoundingClientRect()
    setMenu({ at: { x: r.left, y: r.bottom + 4 }, v })
  }
  if (!data) return <Waiting error={error} retry={reload} />
  return (
    <>
      <ErrorText error={act.error} />
      <ul className="dp-versions" aria-label="Versions">
        <li className="dp-version current">
          <span className="what">
            <span className="dp-version-when">{when(item.mtime)}</span>
            <span className="muted small">Current · {size(item.size)}</span>
          </span>
        </li>
        {data.versions.map((v) => (
          <li key={v.id} className="dp-version">
            <span className="what">
              <span className="dp-version-when">{when(v.mtime)}</span>
              <span className="muted small">{size(v.size)}{/* Who saved over it: who wrote it is not kept. */}{v.author ? ` · replaced by ${v.authorName || v.author}` : ''}</span>
              {naming?.id === v.id ? (
                <form className="dp-inline" onSubmit={(e) => { e.preventDefault(); void act.run(async () => { await filesApi.labelVersion(item.path, v.id, naming.label); setNaming(null) }) }}>
                  <input className="dp-field" aria-label="Version name" autoFocus maxLength={100} value={naming.label} onChange={(e) => setNaming({ id: v.id, label: e.target.value })}
                    onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); setNaming(null) } }} />
                  <Button type="submit" kind="primary">Save</Button>
                </form>
              ) : v.label && <span className="badge badge-accent dp-version-label">{v.label}</span>}
            </span>
            <span className="dp-version-actions">
              {comparable(item, v) && <IconButton icon="compare" label="Compare with current" onClick={() => setComparing(v)} />}
              {mayChange && <IconButton icon="restore" label="Restore version" onClick={() => void restore(v)} />}
              <IconButton icon="more" label="More for this version" aria-haspopup="menu" onClick={(e) => openMenu(e, v)} />
            </span>
          </li>
        ))}
      </ul>
      {menu && <RowMenu at={menu.at} close={() => setMenu(null)} actions={[
        { label: 'Download', icon: 'download', run: () => download(urls.version(item.path, menu.v.id)) },
        { label: menu.v.label ? 'Rename version' : 'Name version', icon: 'tag', hidden: !mayChange, run: () => setNaming({ id: menu.v.id, label: menu.v.label }) },
      ]} />}
      {comparing && pdfCompared(item) ? (
        <Suspense fallback={null}><PdfVersionCompare item={item} version={comparing.id} onClose={() => setComparing(null)} /></Suspense>
      ) : (
        <Dialog open={!!comparing} title="Compare with current" wide onClose={() => setComparing(null)}>
          {comparing && <Suspense fallback={<Loading />}><Compare item={item} version={comparing} /></Suspense>}
        </Dialog>
      )}
    </>
  )
}

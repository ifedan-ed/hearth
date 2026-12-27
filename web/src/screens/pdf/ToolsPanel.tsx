// More tools, one open at a time: marks on the pages (watermark, header
// and footer, page numbers), passwords, making the file smaller,
// recognising scanned text, what the PDF becomes as other files (Word
// and the rest, pictures, print layouts), taking things out of it, repair,
// and comparing it with a version or another PDF. Every tool runs on the
// server; the long ones show how long they have been working and can be
// cancelled (Workspace.tsx).
import { lazy, Suspense, useEffect, useState } from 'react'
import { Button, Loading } from '../../ui/ui'
import { filesApi } from '../files/fapi'
import { folderOf, pdfApi, size, type Comparison } from './api'
import { PickFiles } from '../files/pick'
import { isPdfItem, recentPdfs } from './Pick'
import { PanelHead, reasonFor, Refused, type PanelProps } from './Workspace'
import { JobStatus, Tool, useJob, type Job } from './tools/kit'
import { HeaderFooterForm, PageNumbersForm, WatermarkForm } from './tools/Marks'
import { ProtectForm, UnprotectForm } from './tools/Security'
import { ExportForm, ImagesForm, LayoutForm } from './tools/Convert'
import { RepairForm, SanitizeForm } from './tools/Cleanup'

const CompareView = lazy(() => import('./Compare'))

export default function ToolsPanel({ info, doc, apply, edit, saved, onClose, ocr }: PanelProps) {
  const job = useJob()
  // ?tool= (Workspace.tsx) names the tool open at first.
  const [open, setOpen] = useState(() => new URLSearchParams(location.search).get('tool') ?? '')
  const [preset, setPreset] = useState<'standard' | 'mobile'>('standard')
  const [force, setForce] = useState(false)
  const [versions, setVersions] = useState<{ id: number; mtime: string }[] | null>(null)
  const [version, setVersion] = useState('')
  const [picking, setPicking] = useState(false)
  const [comparison, setComparison] = useState<{ result: Comparison; oldUrl: string } | null>(null)
  useEffect(() => {
    filesApi.versions(info.path).then((r) => setVersions(r.versions ?? []), () => setVersions([]))
  }, [info.etag])

  const canChange = info.canEdit && info.editable
  // Marks on the pages and taking things out change the document's
  // content: a PDF whose own security settings refuse that shows the
  // reason in their place (Workspace.tsx).
  const noContent = reasonFor(info.restricted, 'content')
  const canMark = canChange && !noContent
  const count = doc.numPages
  const marks = { job, count, path: info.path, edit }
  const tool = { id: info.id, canCreate: info.canCreate }
  // A tool that makes a new file of this one, or reads it as it stands,
  // reads what is stored: what is on the screen alone is saved first.
  const making: Job = { ...job, run: (what, fn) => job.run(what, async (signal) => ((await saved()) ? fn(signal) : '')) }
  const compare = (other: { other?: number; version?: number }, oldUrl: string) => making.run('compare', async (signal) => {
    setComparison({ result: await pdfApi.compare(info.id, other, signal), oldUrl })
  })
  const item = { open, onOpen: setOpen }

  return (
    <div className="pdf-panel-body">
      <PanelHead title="More tools" onClose={onClose} />
      {canChange && <Refused reason={noContent} />}
      {canMark && (
        <>
          <Tool id="watermark" icon="watermark" title="Watermark" {...item}><WatermarkForm {...marks} /></Tool>
          <Tool id="header" icon="text" title="Header and footer" {...item}><HeaderFooterForm {...marks} /></Tool>
          <Tool id="numbers" icon="listOrdered" title="Page numbers" {...item}><PageNumbersForm {...marks} /></Tool>
        </>
      )}
      {/* What makes a new file is for a folder that takes one. */}
      {(info.canCreate || (canChange && info.encrypted)) && <Tool id="protect" icon="lock" title="Password" {...item}>
        {info.canCreate && <ProtectForm job={making} {...tool} />}
        {canChange && info.encrypted && (
          <>
            <h3>Remove the password</h3>
            <UnprotectForm job={job} id={info.id} apply={apply} />
          </>
        )}
      </Tool>}
      {canChange && (
        <Tool id="compress" icon="compress" title="Make smaller" {...item}>
          <fieldset className="choice block" aria-label="Make smaller">
            <label><input type="radio" checked={preset === 'standard'} onChange={() => setPreset('standard')} /> Keep the quality</label>
            <label><input type="radio" checked={preset === 'mobile'} onChange={() => setPreset('mobile')} /> Smaller pictures, for phones</label>
          </fieldset>
          <div className="actions start">
            <Button kind="primary" busy={job.running === 'compress'} icon="compress" onClick={() => void job.run('compress', async (signal) => {
              let r: Awaited<ReturnType<typeof pdfApi.compress>> | null = null
              await apply(async (etag) => {
                const c = await pdfApi.compress(info.id, etag, preset, signal)
                r = c
                return c.doc
              })
              const c = r as Awaited<ReturnType<typeof pdfApi.compress>> | null
              if (!c) return ''
              return c.saved ? `${size(c.before)} → ${size(c.after)}, saved as a new version` : `It cannot be made smaller (${size(c.before)})`
            })}>Compress</Button>
          </div>
          <JobStatus job={job} what="compress" />
        </Tool>
      )}
      {canChange && info.ocr && (
        <Tool id="ocr" icon="ocr" title="Recognise text" {...item}>
          <label className="check-row"><input type="checkbox" checked={force} onChange={(e) => setForce(e.target.checked)} /> Also pages that already have text</label>
          {/* Queued, not waited for: the person may leave; a
              notification says when it is done (Workspace, ocr). */}
          <div className="actions start">
            <Button kind="primary" busy={ocr.recognising} disabled={ocr.recognising} icon="ocr" onClick={() => void ocr.run(force)}>
              {ocr.recognising ? 'Recognising…' : 'Recognise text'}
            </Button>
          </div>
          {!ocr.recognising && ocr.note && <p className="muted" role="status">{ocr.note}</p>}
        </Tool>
      )}
      {info.canCreate && (
        <>
          <Tool id="export" icon="exportFile" title="Export" {...item}><ExportForm job={making} {...tool} /></Tool>
          <Tool id="images" icon="image" title="Pages to pictures" {...item}><ImagesForm job={making} count={count} {...tool} /></Tool>
          <Tool id="layout" icon="print" title="Print layout" {...item}><LayoutForm job={making} {...tool} /></Tool>
        </>
      )}
      {canMark && <Tool id="sanitize" icon="hidden" title="Remove comments and hidden data" {...item}><SanitizeForm job={job} id={info.id} etag={info.etag} edit={edit} /></Tool>}
      {canChange && <Tool id="repair" icon="repair" title="Repair" {...item}><RepairForm job={job} id={info.id} apply={apply} /></Tool>}
      <Tool id="compare" icon="compare" title="Compare" {...item}>
        {versions === null ? <Loading /> : versions.length > 0 && (
          <div className="pdf-row">
            <select aria-label="Version to compare with" value={version} onChange={(e) => setVersion(e.target.value)}>
              <option value="">An older version…</option>
              {versions.map((v) => <option key={v.id} value={v.id}>{new Date(v.mtime).toLocaleString()}</option>)}
            </select>
            <Button busy={job.running === 'compare'} disabled={!version} onClick={() => void compare({ version: Number(version) }, `/api/v1/files/versions/${version}/content?path=${encodeURIComponent(info.path)}`)}>Compare</Button>
          </div>
        )}
        <Button icon="compare" onClick={() => setPicking(true)}>With another PDF…</Button>
        <JobStatus job={job} what="compare" />
      </Tool>
      {picking && <PickFiles title="Compare with" action="Compare" accept={isPdfItem} recent={recentPdfs} start={folderOf(info.path)} onClose={() => setPicking(false)}
        onPick={([it]) => { setPicking(false); void compare({ other: it.id }, `/api/v1/files/content?path=${encodeURIComponent(it.path)}`) }} />}
      {comparison && (
        <Suspense fallback={<Loading />}>
          <CompareView result={comparison.result} oldUrl={comparison.oldUrl} newUrl={`/api/v1/files/content?path=${encodeURIComponent(info.path)}&v=${encodeURIComponent(info.etag)}`} onClose={() => setComparison(null)} />
        </Suspense>
      )}
    </div>
  )
}

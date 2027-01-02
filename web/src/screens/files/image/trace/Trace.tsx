// Turn a picture into an SVG: shapes instead of pixels, sharp at any
// size. What it is traced as (a logo, a line drawing, a photo), the
// colours and the detail, with the result shown as they change and its
// size said plainly. Saved as a new file beside the picture. The tracing
// runs in a worker (trace.worker.ts); laid out as the picture editor is
// (editor.css).
import { useEffect, useMemo, useRef, useState } from 'react'
import type { SelectionDialogProps } from '../../../../shell/modules'
import { useBackCloses } from '../../../../lib/viewport'
import { EditorBar } from '../../../../ui/editorbar'
import { Icon } from '../../../../ui/icons'
import { Button, ErrorText, IconButton, Loading, toast, useAction } from '../../../../ui/ui'
import { filesApi, urls } from '../../fapi'
import { join, parent } from '../../paths'
import { splitExt, uniqueName } from '../../names'
import { pictureWorker } from '../worker'
import { Choice, Slider } from '../controls'
import { jobFor, KINDS, MOST, sizeWords, START, type Settings } from './presets'
import type { Answer } from './trace.worker'
import '../editor.css'
import './trace.css'

type Traced = { url: string; blob: Blob; shapes: number; width: number; height: number }

function show(dialog: HTMLDialogElement | null) {
  if (!dialog) return
  dialog.showModal()
  return () => dialog.close()
}

export function Trace({ items: [item], onDone, onClose }: SelectionDialogProps) {
  const [s, setS] = useState<Settings>(START.logo)
  const [traced, setTraced] = useState<Traced | null>(null)
  const [working, setWorking] = useState(true)
  const [failed, setFailed] = useState('')
  const [original, setOriginal] = useState(false)
  useBackCloses(true, onClose, true)
  const src = urls.preview(item.path, 2048) + '&v=' + encodeURIComponent(item.etag)

  const worker = useRef<Worker>(undefined)
  const asked = useRef(0)
  useEffect(() => {
    const w = pictureWorker('trace')
    worker.current = w
    // A worker that failed answers nothing more.
    w.onerror = () => { worker.current = undefined; setFailed('The picture could not be traced'); setWorking(false) }
    w.onmessage = ({ data }: MessageEvent<Answer>) => {
      if (data.n !== asked.current) return
      setWorking(false)
      if ('error' in data) return setFailed(data.error)
      setFailed('')
      setTraced({ blob: data.svg, url: URL.createObjectURL(data.svg), shapes: data.shapes, width: data.width, height: data.height })
    }
    return () => w.terminate()
  }, [])
  useEffect(() => () => { if (traced) URL.revokeObjectURL(traced.url) }, [traced])
  // A slider being dragged asks once it rests.
  useEffect(() => {
    if (!worker.current) return
    setWorking(true)
    const t = setTimeout(() => worker.current?.postMessage({ n: ++asked.current, job: jobFor(src, s) }), 250)
    return () => clearTimeout(t)
  }, [s, src])

  const words = useMemo(() => traced && sizeWords(traced.blob.size, item.size), [traced, item.size])
  const save = useAction(async () => {
    const dir = parent(item.path)
    const taken = (await filesApi.list(dir)).children.map((i) => i.name)
    const it = await filesApi.create(join(dir, uniqueName(`${splitExt(item.name)[0]}.svg`, taken)), traced!.blob)
    toast(`Saved as ${it.name}`)
    onDone()
    onClose()
  })

  return (
    <dialog ref={show} className="ed" data-surface="dialog" aria-label="Turn into SVG" onCancel={(e) => { if (e.target === e.currentTarget) { e.preventDefault(); onClose() } }}>
      <div className="ed-bar" data-surface="toolbar">
        <EditorBar lead={<IconButton icon="x" label="Close" onClick={onClose} />}
          title={<><Icon name="vector" size={24} /><span className="ed-name" title={item.name}>{item.name}</span><span className="ed-status">Turn into SVG</span></>}>
          <Button kind="primary" icon="save" busy={save.busy} disabled={!traced || working || traced.blob.size > MOST} onClick={() => void save.run()}>Save</Button>
        </EditorBar>
      </div>
      <ErrorText error={save.error} />
      <div className="ed-main tr">
        <div className="ed-stage" aria-busy={working}>
          {original ? <img className="tr-shown" src={src} alt="The picture" /> : traced ? <img className="tr-shown" src={traced.url} alt="The drawing" data-testid="traced" /> : !failed && <Loading />}
          {working && traced && <span className="tr-working" role="status">Tracing…</span>}
        </div>
        <aside className="ed-panel" aria-label="Turn into SVG" data-surface="panel">
          <div className="ed-tool">
            <div className="ed-group">
              <div className="ed-chips" role="radiogroup" aria-label="Kind of picture">
                {KINDS.map(([kind, name]) => <button key={kind} type="button" role="radio" aria-checked={s.kind === kind} className={s.kind === kind ? 'on' : ''} onClick={() => setS(START[kind])}>{name}</button>)}
              </div>
              <div className="tr-result" role="status">
                {failed ? <span className="tr-warning">{failed}</span> : words && (
                  <>
                    <span>{words.text} · {traced!.shapes} {traced!.shapes === 1 ? 'shape' : 'shapes'}</span>
                    {words.warning && <span className="tr-warning">{words.warning}</span>}
                  </>
                )}
              </div>
              {s.kind !== 'drawing' && <Slider label="Colours" min={2} max={64} value={s.colours} onChange={(n) => setS({ ...s, colours: Math.max(2, n) })} />}
              <Slider label="Detail" min={1} max={5} value={s.detail} onChange={(n) => setS({ ...s, detail: Math.max(1, n) })} />
              <Choice label="Show" value={original ? 'picture' : 'drawing'} options={[['drawing', 'SVG'], ['picture', 'Picture']] as const} onChange={(v) => setOriginal(v === 'picture')} />
            </div>
          </div>
        </aside>
      </div>
    </dialog>
  )
}

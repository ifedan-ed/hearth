// The panels of the tools that draw marks: Markup (arrows, boxes, pen,
// redaction) and Watermark. A chunk of their own, loaded when one is
// opened, so that opening the editor does not wait for them.
import { useState } from 'react'
import { Icon } from '../../../ui/icons'
import { Button, IconButton } from '../../../ui/ui'
import { urls, type Item } from '../fapi'
import { PickFiles } from '../pick'
import { Colours, Slider } from './controls'
import type { Edit, Watermark } from './editState'
import { isPicture } from './kinds'
import { useSlide, type Pen } from './panels'

type Set = (p: Partial<Edit>, merge?: boolean) => void

const KINDS: { kind: Pen['kind']; label: string; icon: 'arrow' | 'box' | 'pencil' | 'redact' }[] = [
  { kind: 'arrow', label: 'Arrow', icon: 'arrow' },
  { kind: 'box', label: 'Box', icon: 'box' },
  { kind: 'pen', label: 'Pen', icon: 'pencil' },
  { kind: 'redact', label: 'Redact', icon: 'redact' },
]

export function MarkupPanel({ pen, setPen, edit, set }: { pen: Pen; setPen: (p: Pen) => void; edit: Edit; set: Set }) {
  const drawn = edit.shapes.some((s) => s.kind !== 'text')
  return (
    <div className="ed-group">
      <div className="ed-chips" role="radiogroup" aria-label="Draw">
        {KINDS.map((k) => (
          <button key={k.kind} type="button" role="radio" aria-checked={pen.kind === k.kind} className={pen.kind === k.kind ? 'on' : ''} onClick={() => setPen({ ...pen, kind: k.kind })}>
            <Icon name={k.icon} size={18} />{k.label}
          </button>
        ))}
      </div>
      {pen.kind !== 'redact' && (
        <>
          <Colours label="Colour" value={pen.color} onChange={(color) => setPen({ ...pen, color })} />
          <div className="ed-chips" role="radiogroup" aria-label="Width">
            {[3, 6, 12].map((w, i) => <button key={w} type="button" role="radio" aria-checked={pen.width === w} className={pen.width === w ? 'on' : ''} onClick={() => setPen({ ...pen, width: w })}>{['Thin', 'Medium', 'Thick'][i]}</button>)}
          </div>
        </>
      )}
      {(drawn || edit.redactions.length > 0) && <Button kind="ghost" onClick={() => set({ shapes: edit.shapes.filter((s) => s.kind === 'text'), redactions: [] })}>Clear all</Button>}
    </div>
  )
}

const ANCHORS: Watermark['anchor'][] = ['tl', 'tc', 'tr', 'cl', 'c', 'cr', 'bl', 'bc', 'br']

export function WatermarkPanel({ edit, set }: { edit: Edit; set: Set }) {
  const slide = useSlide(set)
  const [picking, setPicking] = useState(false)
  const wm: Watermark = edit.watermark ?? { text: '', anchor: 'br', size: 0.3, opacity: 0.7, color: '#ffffff' }
  const put = (p: Partial<Watermark>, merge = false) => (merge ? slide.move({ watermark: { ...wm, ...p } }) : set({ watermark: { ...wm, ...p } }))
  return (
    <div className="ed-group">
      <div className="ed-chips" role="radiogroup" aria-label="Kind">
        <button type="button" role="radio" aria-checked={!wm.file} className={!wm.file ? 'on' : ''} onClick={() => put({ file: undefined })}>Text</button>
        <button type="button" role="radio" aria-checked={!!wm.file} className={wm.file ? 'on' : ''} onClick={() => setPicking(true)}>Picture</button>
      </div>
      {!wm.file
        ? <input className="ed-input" aria-label="Watermark text" placeholder="Text" value={wm.text ?? ''} maxLength={200} onChange={(e) => put({ text: e.target.value }, true)} onBlur={slide.done} />
        : <div className="ed-row"><Icon name="image" size={18} /><span className="ed-file">{wm.file.name}</span><IconButton icon="x" label="Remove picture" onClick={() => put({ file: undefined })} /></div>}
      <div className="ed-grid" role="radiogroup" aria-label="Position">
        {ANCHORS.map((a) => <button key={a} type="button" role="radio" aria-checked={wm.anchor === a} aria-label={a} className={wm.anchor === a ? 'on' : ''} onClick={() => put({ anchor: a })}><span /></button>)}
      </div>
      <label className="ed-check"><input type="checkbox" checked={wm.anchor === 'tile'} onChange={(e) => put({ anchor: e.target.checked ? 'tile' : 'br' })} />Repeat across</label>
      <Slider label="Size" min={2} max={100} value={Math.round(wm.size * 100)} onChange={(v) => put({ size: v / 100 }, true)} onDone={slide.done} />
      <Slider label="Opacity" min={0} max={100} value={Math.round(wm.opacity * 100)} onChange={(v) => put({ opacity: v / 100 }, true)} onDone={slide.done} />
      {!wm.file && (
        <Colours label="Colour" value={wm.color} onChange={(color) => put({ color })} />
      )}
      {edit.watermark && <Button kind="ghost" onClick={() => set({ watermark: null })}>Remove watermark</Button>}
      {picking && <PickFiles title="Watermark picture" action="Use" accept={isPicture} onClose={() => setPicking(false)}
        onPick={([it]: Item[]) => { setPicking(false); put({ file: { id: it.id, name: it.name, url: urls.preview(it.path, 1024) + '&v=' + encodeURIComponent(it.etag) } }) }} />}
    </div>
  )
}

// The Text tool of the picture editor: words on the picture, at the top
// and the bottom as a meme has them, or anywhere. A text is chosen by its
// name in the panel or by pressing it on the picture, moved by dragging
// it and sized by its corner or the slider. A chunk of its own with its
// styles, loaded when the tool is opened; the letters themselves are
// drawn by the editor's one description of drawings (editState.ts,
// shapeParts), here and on the server, in the same fonts.
import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent as ReactPointerEvent } from 'react'
import { Icon } from '../../../ui/icons'
import { IconButton } from '../../../ui/ui'
import { frameSize, TEXT_FONTS, type Edit, type Shape, type TextFont, type TextShape } from './editState'
import { Choice, Colours, Slider } from './controls'
import { useSlide } from './panels'
import { boxOf, clampSize, drag, settle, SIZE, startSize, undrawable, type Measure, type Place } from './textShapes'
import './textTool.css'

type SetEdit = (p: Partial<Edit>, merge?: boolean) => void
type ToolProps = { edit: Edit; set: SetEdit; size: { width: number; height: number }; chosen: string; choose: (id: string) => void }

const isText = (s: Shape): s is TextShape => s.kind === 'text'
const placeOf = (edit: Edit, size: ToolProps['size']): Place => ({ crop: edit.crop, frame: frameSize(edit, size.width, size.height) })

let pen: CanvasRenderingContext2D | null = null
const measure: Measure = (line, font) => {
  pen ??= document.createElement('canvas').getContext('2d')!
  pen.font = fontOf(font)
  return pen.measureText(line).width / 100
}
const fontOf = (f: TextFont) => `${TEXT_FONTS[f].weight} 100px ${TEXT_FONTS[f].family.replace('DejaVu Sans', '"DejaVu Sans"')}`
// The files a text needs: DejaVu Sans, four times Anton's size, only for
// itself and for the letters Anton has not.
const filesOf = (t: TextShape) => [
  ...(t.font === 'meme' ? ['100px Anton'] : []),
  ...(t.font === 'plain' || /[^\u0020-\u017F\u1EA0-\u1EF9\u2010-\u2026\s]/.test(t.text) ? ['700 100px "DejaVu Sans"'] : []),
]

// put writes one text into the edit: over the one of its name, or new.
const put = (edit: Edit, t: TextShape): Partial<Edit> =>
  ({ shapes: edit.shapes.some((s) => isText(s) && s.id === t.id) ? edit.shapes.map((s) => (isText(s) && s.id === t.id ? t : s)) : [...edit.shapes, t] })

const FONTS: [TextFont, string][] = [['meme', 'Meme'], ['plain', 'Plain']]
const OUTLINES: [number, string][] = [[0, 'None'], [0.03, 'Thin'], [0.06, 'Thick']]

export function TextPanel({ edit, set, size, chosen, choose }: ToolProps) {
  const texts = edit.shapes.filter(isText)
  const place = placeOf(edit, size)
  // The style a new text takes: the last one chosen here.
  const [style, setStyle] = useState<Pick<TextShape, 'color' | 'outline' | 'font'> & { size: number }>(() => ({ color: '#ffffff', outline: 0.06, font: 'meme', size: startSize(place) }))
  const blank = (id: string): TextShape => ({ kind: 'text', id, at: id === 'top' || id === 'bottom' ? id : null, x: place.crop.x + place.crop.w / 2, y: place.crop.y + place.crop.h / 2, text: '', lines: [], ...style })
  const now = texts.find((t) => t.id === chosen) ?? blank(chosen)
  const names = [...new Set(['top', 'bottom', ...texts.map((t) => t.id)])]
  const field = useRef<HTMLTextAreaElement>(null)
  const typing = useRef(false)
  // Another text's typing is an undo step of its own.
  useEffect(() => { typing.current = false }, [chosen])
  const slide = useSlide(set)
  const latest = useRef(edit)
  latest.current = edit

  const change = (p: Partial<TextShape>) => settle({ ...now, ...p }, place, measure)
  const restyle = (p: Partial<typeof style>, how: SetEdit = set) => {
    setStyle((s) => ({ ...s, ...p }))
    if (texts.some((t) => t.id === chosen)) how(put(edit, change(p)))
  }
  const files = filesOf(now).join('|')
  // A font still on its way measured wrong: once it is there (and once
  // the crop has moved) every text is broken again, in the same undo step.
  useEffect(() => {
    let live = true
    void Promise.all(files.split('|').map((f) => document.fonts.load(f, 'A'))).then(() => {
      if (!live) return
      const shapes = latest.current.shapes.map((s) => (isText(s) ? settle(s, place, measure) : s))
      if (JSON.stringify(shapes) !== JSON.stringify(latest.current.shapes)) set({ shapes }, true)
    })
    return () => { live = false }
  }, [files, edit.crop, place.frame[0], place.frame[1]]) // eslint-disable-line react-hooks/exhaustive-deps

  const add = () => {
    const id = `t${Date.now()}`
    set(put(edit, blank(id)))
    choose(id)
    setTimeout(() => field.current?.focus())
  }
  const left = undrawable(now.text)
  return (
    // The words keep the focus, and a phone its keyboard, while another
    // text or a style is pressed.
    <div className="ed-group tx" onMouseDown={(e) => { if (e.target instanceof Element && e.target.closest('button')) e.preventDefault() }}>
      <div className="ed-chips" role="radiogroup" aria-label="Text to edit">
        {names.map((id) => (
          <button key={id} type="button" role="radio" aria-checked={id === chosen} className={id === chosen ? 'on' : ''} onClick={() => choose(id)}>
            <span className="tx-name" dir="auto">{id === 'top' ? 'Top' : id === 'bottom' ? 'Bottom' : texts.find((t) => t.id === id)?.text.trim() || 'Text'}</span>
          </button>
        ))}
        <button type="button" aria-label="Add text" title="Add text" onClick={add}><Icon name="plus" size={18} /></button>
      </div>
      <div className="tx-words">
        <textarea ref={field} className="ed-input" aria-label="Text" dir="auto" rows={2} maxLength={500} value={now.text}
          onChange={(e) => { set(put(edit, change({ text: e.target.value })), typing.current); typing.current = true }}
          onBlur={() => { typing.current = false }} />
        {!['top', 'bottom'].includes(chosen) && (
          <IconButton type="button" icon="trash" label="Remove text" onClick={() => { set({ shapes: edit.shapes.filter((s) => !isText(s) || s.id !== chosen) }); choose('top') }} />
        )}
      </div>
      {left.length > 0 && <p className="tx-left" role="status">Left out, no letters for them: {left.join(' ')}</p>}
      <Slider label="Size" min={SIZE.min} max={SIZE.max} value={now.size} onDone={slide.done} onChange={(v) => restyle({ size: clampSize(v) }, slide.move)} />
      <Colours label="Colour" value={now.color} onChange={(color) => restyle({ color })} onOther={(color) => restyle({ color }, slide.move)} onDone={slide.done} />
      <Choice label="Outline" value={now.outline} options={OUTLINES} onChange={(outline) => restyle({ outline })} />
      <Choice label="Letters" value={now.font} options={FONTS} onChange={(font) => restyle({ font })} />
    </div>
  )
}

// TextLayer is what moves and sizes the texts, over the picture: a box
// around each, the chosen one's drawn with its corner.
export function TextLayer({ edit, set, size, chosen, choose }: ToolProps) {
  const layer = useRef<HTMLDivElement>(null)
  const held = useRef<{ t: TextShape; x: number; y: number; corner: boolean; moved: boolean } | null>(null)
  const [moving, setMoving] = useState(false)
  const place = placeOf(edit, size)
  const texts = useMemo(() => edit.shapes.filter(isText).filter((t) => t.lines.length), [edit.shapes])
  const down = (t: TextShape, corner: boolean) => (e: ReactPointerEvent) => {
    e.stopPropagation()
    layer.current!.setPointerCapture(e.pointerId)
    choose(t.id)
    held.current = { t, x: e.clientX, y: e.clientY, corner, moved: false }
  }
  const move = (e: ReactPointerEvent) => {
    const h = held.current
    if (!h) return
    const r = layer.current!.getBoundingClientRect()
    const [dx, dy] = [(e.clientX - h.x) / r.width, (e.clientY - h.y) / r.height]
    // A finger is never quite still: a tap chooses and moves nothing.
    if (!h.moved && Math.hypot(e.clientX - h.x, e.clientY - h.y) < 4) return
    let t = drag(h.t, dx, dy, place)
    if (h.corner) {
      // The corner goes with the finger: the box grows around its middle.
      const b = boxOf(h.t, place.frame, measure)
      t = settle({ ...h.t, size: clampSize(h.t.size * Math.max(0.1, 1 + dx / (b.w / 2))) }, place, measure)
    }
    set(put(edit, t), h.moved)
    h.moved = true
    setMoving(!h.corner)
  }
  const up = () => { held.current = null; setMoving(false) }
  const keys = (t: TextShape) => (e: KeyboardEvent) => {
    const step = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[e.key]
    if (!step) return
    e.preventDefault()
    set(put(edit, { ...drag(t, step[0] * 0.02, step[1] * 0.02, place) }))
  }
  const pct = (v: number) => `${v * 100}%`
  const c = edit.crop
  return (
    <div ref={layer} className="tx-layer" onPointerMove={move} onPointerUp={up} onPointerCancel={up}>
      {moving && texts.some((t) => t.id === chosen && t.x === c.x + c.w / 2) && <span className="tx-middle" style={{ left: pct(c.x + c.w / 2) }} />}
      {texts.map((t) => {
        const b = boxOf(t, place.frame, measure)
        return (
          <div key={t.id} className={`tx-box${t.id === chosen ? ' on' : ''}`} role="button" tabIndex={0} aria-label={`Move “${t.text.trim()}”`}
            style={{ left: pct(b.x), top: pct(b.y), width: pct(b.w), height: pct(b.h) }} onPointerDown={down(t, false)} onFocus={() => choose(t.id)} onKeyDown={keys(t)}>
            {t.id === chosen && <span className="tx-corner" data-testid="text-corner" onPointerDown={down(t, true)} />}
          </div>
        )
      })}
    </div>
  )
}

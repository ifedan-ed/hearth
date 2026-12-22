// The editor's tool panels: each changes the Edit through set (a slider
// being dragged merges into one undo step).
import { useEffect, useId, useRef, useState } from 'react'
import { Icon } from '../../../ui/icons'
import { Button, Copy, Field, IconButton } from '../../../ui/ui'
import { PickFiles } from '../pick'
import { urls, type Item } from '../fapi'
import { size as bytes } from '../paths'
import { ownFormat, picturesApi, PRESET_GROUPS, presetOf, SIZE_PRESETS, type PictureInfo } from './api'
import { isPicture } from './kinds'
import { ASPECTS, aspectRatio, effectiveAdjust, FILTERS, fitAspect, FULL, frameSize, hasQuality, isFull, NO_ADJUST, recipe, type Adjust, type Aspect, type Edit, type Format, type PictureSize, type Watermark } from './editState'
import { MAX_PERCENT, maxSide, resizeFromCropFields, setSide, type BoxFit, type Resize } from './resize'
import { cpuColour, drawGeometry } from './render'
import '../../../ui/shared.css'

type Set = (p: Partial<Edit>, merge?: boolean) => void

export type Pen = { kind: 'arrow' | 'box' | 'text' | 'pen' | 'redact'; color: string; width: number }

const ASPECT_NAMES: Record<Aspect, string> = { free: 'Free', original: 'Original', '1:1': 'Square', '4:3': '4:3', '3:2': '3:2', '16:9': '16:9', '3:4': '3:4', '2:3': '2:3', '9:16': '9:16' }

// Slider is a labelled range with its value; a double click resets it.
function Slider({ label, value, min, max, onChange, onDone }: { label: string; value: number; min: number; max: number; onChange: (v: number) => void; onDone?: () => void }) {
  return (
    <label className="ed-slider">
      <span className="ed-slider-head"><span>{label}</span><output>{value > 0 && min < 0 ? `+${value}` : value}</output></span>
      <input type="range" aria-label={label} min={min} max={max} step={1} value={value} onChange={(e) => onChange(Number(e.target.value))}
        onPointerUp={onDone} onKeyUp={onDone} onDoubleClick={() => { onChange(0); onDone?.() }} />
    </label>
  )
}

// useSlide gives a slider's handlers: the first move of a drag is a new
// undo step, the rest of it merges into that step.
function useSlide(set: Set) {
  const moving = useRef(false)
  return {
    move: (p: Partial<Edit>) => { set(p, moving.current); moving.current = true },
    done: () => { moving.current = false },
  }
}

// Preserve a cleared number while the next digit is being typed. A real
// zero has to stay visible so it can be corrected.
const numberOrNull = (field: HTMLInputElement) => Number.isFinite(field.valueAsNumber) ? field.valueAsNumber : null

// A field shows the value the person typed, including an incomplete or
// invalid size. Only a linked side is calculated from the original.
function sideValue(size: Resize | null, plan: PictureSize, side: 'width' | 'height') {
  if (size?.kind === 'box') return size[side] ?? ''
  if (size?.kind === side) return size.value ?? ''
  return plan.error ? '' : plan[side]
}

// useEstimate renders the edit on the server as it would be saved (after
// a pause, so a slider's drag or typing asks once) and gives its file
// size and pixels; null while the edit is not valid. A result is kept
// with the recipe and version it belongs to, so a changed edit never
// shows an earlier size.
export type Estimate = { bytes: number; width: number; height: number } | 'failed' | 'measuring' | null
export function useEstimate(item: Item, info: PictureInfo, edit: Edit, plan: PictureSize): Estimate {
  const [est, setEst] = useState<{ key: string; etag: string; value: Estimate }>()
  let key: string | null = null
  try {
    key = plan.error ? null : JSON.stringify(recipe(edit, info.width, info.height))
  } catch {
    key = null
  }
  useEffect(() => {
    if (!key) return
    let live = true
    const t = setTimeout(() => {
      picturesApi.estimate(item.id, JSON.parse(key)).then(
        (r) => live && setEst({ key, etag: item.etag, value: { bytes: r.bytes, width: r.width, height: r.height } }),
        () => live && setEst({ key, etag: item.etag, value: 'failed' }),
      )
    }, 600)
    return () => { live = false; clearTimeout(t) }
  }, [item.id, item.etag, key])
  if (!key) return null
  return est?.key === key && est.etag === item.etag ? est.value : 'measuring'
}

// estimateText says an estimate in a few words: "380 KB", "Measuring…".
export function estimateText(est: Estimate): string {
  if (est === null) return '–'
  if (est === 'measuring') return 'Measuring…'
  if (est === 'failed') return 'Unavailable'
  return bytes(est.bytes)
}

const FIT_NAMES: Record<BoxFit, string> = { contain: 'Fit', cover: 'Fill', exact: 'Stretch' }
const FIT_NOTES: Record<BoxFit, string> = { contain: 'Fit adds borders where needed.', cover: 'Fill cuts the edges to fill the frame.', exact: 'Stretch changes the shape to fill the frame.' }

// Switching units is a view change. In particular it must never round a
// percentage to a width and back, or discard a fitted box just by looking.
//
// The panel shows the size before and after, with the file size the
// server measures, and its foot (the editor's) applies or cancels the
// new size: nothing is written until Save, which asks again.
export function ResizePanel({ item, info, edit, set, plan, onApply }: { item: Item; info: PictureInfo; edit: Edit; set: Set; plan: PictureSize; onApply: () => void }) {
  const size = edit.resize
  const box = size?.kind === 'box' ? size : null
  const [percent, setPercent] = useState(size?.kind === 'percent')
  const slide = useSlide(set)
  const issue = useId()
  const limit = maxSide(edit.output.format)
  const est = useEstimate(item, info, edit, plan)
  const invalid = plan.error ? { 'aria-invalid': true, 'aria-describedby': issue } : {}
  const choose = (byPercent: boolean) => {
    slide.done()
    setPercent(byPercent)
  }
  const issueText = plan.error && size && (size.kind === 'percent') !== percent
    ? percent ? 'Complete the pixel size or enter a percentage.' : 'Correct the percentage or enter a pixel size.'
    : plan.error
  const scale = size?.kind === 'percent' ? size.value : box || plan.error ? null
    : Math.round(10000 * (size?.kind === 'height' ? plan.height / plan.source.height : plan.width / plan.source.width)) / 100
  const preset = box ? presetOf(box.width, box.height) : undefined
  const pickPreset = (id: string) => {
    const p = SIZE_PRESETS.find((x) => x.id === id)
    slide.done()
    if (!p) return set({ resize: null })
    setPercent(false)
    set({ resize: { kind: 'box', width: p.width, height: p.height, fit: box?.fit ?? 'cover', fill: box?.fill ?? '#ffffff' } })
  }
  const after = plan.error ? null : { w: plan.width, h: plan.height }
  return (
    <form className="stack ed-resize" onSubmit={(ev) => { ev.preventDefault(); slide.done(); if (!plan.error) onApply() }}>
      <div className="ed-before-after" data-testid="resize-summary">
        <div>
          <span className="ed-ba-label">Before</span>
          <strong>{plan.source.width} × {plan.source.height}</strong>
          <span className="ed-ba-size">{bytes(item.size)}</span>
        </div>
        <Icon name="chevron" size={20} />
        <div className={after && (after.w !== plan.source.width || after.h !== plan.source.height) ? 'changed' : ''}>
          <span className="ed-ba-label">After</span>
          <strong>{after ? `${after.w} × ${after.h}` : '–'}</strong>
          <span className="ed-ba-size" aria-live="polite" data-testid="resize-estimate">{estimateText(est)}</span>
        </div>
      </div>
      <div className="row ed-units">
        <div className="segmented" role="group" aria-label="Size by">
          <button type="button" aria-pressed={!percent} onClick={() => choose(false)}>Pixels</button>
          <button type="button" aria-pressed={percent} onClick={() => choose(true)}>Percentage</button>
        </div>
        <Button type="button" kind="ghost" onClick={() => { if (size) set({ resize: null }); setPercent(false) }}>Reset size</Button>
      </div>
      {!isFull(edit.crop) && <span className="muted">Selection {plan.source.width} × {plan.source.height} px</span>}
      {percent ? <>
        <Field label="Scale (%)" type="number" inputMode="decimal" step="any" min={0} max={MAX_PERCENT}
          value={scale ?? ''} placeholder={box ? 'Custom size' : undefined} {...invalid}
          onChange={(e) => slide.move({ resize: { kind: 'percent', value: numberOrNull(e.currentTarget) } })} onBlur={slide.done} />
        <div className="ed-chips" aria-label="Scale presets">
          {[25, 50, 75, 150, 200, 400].map((p) => <button key={p} type="button" className={p === scale ? 'on' : ''} aria-pressed={p === scale}
            onClick={() => set({ resize: { kind: 'percent', value: p } })}>{p}%</button>)}
        </div>
      </> : <>
        <div className="field-row">
          {(['width', 'height'] as const).map((side) => (
            <Field key={side} className="grow" label={side === 'width' ? 'Width (px)' : 'Height (px)'} type="number" inputMode="numeric"
              min={1} max={limit} value={sideValue(size, plan, side)} {...invalid}
              onChange={(e) => slide.move({ resize: setSide(size, side, numberOrNull(e.currentTarget)) })} onBlur={slide.done} />
          ))}
        </div>
        <label className="ed-check">
          <input type="checkbox" checked={!box} onChange={() => set({ resize: box
            ? { kind: 'width', value: box.width }
            : {
              kind: 'box', fit: 'contain', fill: '#ffffff',
              // An invalid plan shows the original in the preview. Keep
              // the entered side so unlocking cannot silently replace it.
              width: size?.kind === 'width' ? size.value : plan.width,
              height: size?.kind === 'height' ? size.value : plan.height,
            } })} />
          Keep proportions
        </label>
        {box && (
          <div className="row ed-fit" role="group" aria-label="Picture fit">
            {(['contain', 'cover', 'exact'] as const).map((fit) => (
              <label className="ed-check" key={fit}><input type="radio" name="picture-fit" checked={box.fit === fit}
                onChange={() => set({ resize: { ...box, fit } })} />{FIT_NAMES[fit]}</label>
            ))}
            {box.fit === 'contain' && <label className="ed-check">Background
              <input type="color" value={box.fill} onChange={(e) => slide.move({ resize: { ...box, fill: e.target.value } })} onBlur={slide.done} />
            </label>}
          </div>
        )}
      </>}
      {box && !plan.error && <span className="muted">{FIT_NOTES[box.fit]}</span>}
      <label className="batch-field">
        <span>Preset size</span>
        <select className="ed-input" aria-label="Preset size" value={preset?.id ?? ''} onChange={(ev) => pickPreset(ev.target.value)}>
          <option value="">{box && !preset ? 'Custom' : 'None'}</option>
          {PRESET_GROUPS.map((g) => (
            <optgroup key={g} label={g}>
              {SIZE_PRESETS.filter((p) => p.group === g).map((p) => <option key={p.id} value={p.id}>{p.label} · {p.width} × {p.height}</option>)}
            </optgroup>
          ))}
        </select>
      </label>
      {issueText && <div id={issue} className="field-error" role="alert">{issueText}</div>}
      {/* Enter in a field applies, as the foot's Apply does. */}
      <button type="submit" hidden tabIndex={-1} aria-hidden />
    </form>
  )
}

export function CropPanel({ edit, set, info, onResize }: { edit: Edit; set: Set; info: PictureInfo; onResize: () => void }) {
  const form = useRef<HTMLFormElement>(null)
  const switchToResize = () => {
    if (form.current) {
      const data = new FormData(form.current)
      const side = (name: string) => {
        const value = data.get(name)
        return value === null || value === '' ? null : Number(value)
      }
      const next = resizeFromCropFields(edit.resize, side('width'), side('height'))
      if (next !== edit.resize) set({ resize: next })
    }
    onResize()
  }
  const [fw, fh] = frameSize(edit, info.width, info.height)
  const exact = edit.resize?.kind === 'crop' ? edit.resize : null
  const resize = exact ? null : edit.resize
  const limit = maxSide(edit.output.format)
  const pick = (a: Aspect) => {
    const r = aspectRatio(a, fw, fh)
    set({ aspect: a, crop: r ? fitAspect(FULL, r, fw, fh) : edit.crop, resize })
  }
  // A preset is an exact crop: its ratio framed in the middle, the
  // selection then scaled to the preset's pixels.
  const exactCrop = (width: number, height: number) => {
    const aspect = width / height
    set({ aspect, crop: fitAspect(FULL, aspect, fw, fh), resize: { kind: 'crop', width, height } })
  }
  const preset = exact ? presetOf(exact.width, exact.height) : undefined
  return (
    <div className="ed-group">
      <div className="ed-chips" role="radiogroup" aria-label="Aspect ratio">
        {ASPECTS.map((a) => (
          <button key={a} type="button" role="radio" aria-checked={edit.aspect === a} className={edit.aspect === a ? 'on' : ''} onClick={() => pick(a)}>{ASPECT_NAMES[a]}</button>
        ))}
      </div>
      <label className="batch-field">
        <span>Preset size</span>
        <select className="ed-input" aria-label="Crop preset" value={preset?.id ?? ''} onChange={(ev) => {
          const p = SIZE_PRESETS.find((x) => x.id === ev.target.value)
          if (p) exactCrop(p.width, p.height)
        }}>
          <option value="">{exact && !preset ? 'Custom' : 'None'}</option>
          {PRESET_GROUPS.map((g) => (
            <optgroup key={g} label={g}>
              {SIZE_PRESETS.filter((p) => p.group === g).map((p) => <option key={p.id} value={p.id}>{p.label} · {p.width} × {p.height}</option>)}
            </optgroup>
          ))}
        </select>
      </label>
      <div className="row ed-crop-heading">
        <span>Exact crop</span>
        <Button type="button" kind="ghost" icon="resize" onClick={switchToResize}>{isFull(edit.crop) ? 'Resize without cropping' : 'Resize selection'}</Button>
      </div>
      <form ref={form} className="ed-crop-size" key={`${edit.aspect}:${exact?.width}:${exact?.height}`}
        onReset={() => set({ crop: FULL, aspect: 'free', resize })}
        onSubmit={(e) => {
          e.preventDefault()
          const data = new FormData(e.currentTarget)
          const width = Number(data.get('width'))
          const height = Number(data.get('height'))
          const aspect = width / height
          set({ aspect, crop: fitAspect(edit.crop, aspect, fw, fh), resize: { kind: 'crop', width, height } })
        }}>
        <Field label="Crop width (px)" name="width" type="number" inputMode="numeric" min={1} max={limit} required defaultValue={exact?.width ?? ''} />
        <Field label="Crop height (px)" name="height" type="number" inputMode="numeric" min={1} max={limit} required defaultValue={exact?.height ?? ''} />
        <div className="actions">
          <Button type="reset" kind="ghost">Reset</Button>
          <Button type="submit">Apply crop</Button>
        </div>
      </form>
    </div>
  )
}

// The colours around a picture turned by an angle: transparent is kept
// by PNG, WebP, AVIF, GIF, TIFF and icons (JPEG writes it white).
const CORNER_FILLS: [string, string][] = [['#ffffff00', 'Transparent'], ['#ffffff', 'White'], ['#000000', 'Black']]

// RotatePanel: quarter turns and flips, and a turn by any angle that
// either cuts the corners off (straighten, up to 45 degrees, the picture
// stays full) or keeps them in a colour (any angle, the canvas grows).
export function RotatePanel({ edit, set }: { edit: Edit; set: Set }) {
  const slide = useSlide(set)
  const [fill, setFill] = useState(edit.angle !== 0)
  const value = fill ? edit.angle : edit.straighten
  const max = fill ? 180 : 45
  const resize = edit.resize?.kind === 'crop' ? null : edit.resize
  const turn = (d: number) => {
    // A turn swaps the sides: the crop starts again on the turned picture.
    set({ turns: (edit.turns + d + 4) % 4, crop: FULL, aspect: edit.aspect === 'original' ? 'original' : 'free', resize })
  }
  const setAngle = (v: number, merge = true) => {
    const deg = Math.max(-max, Math.min(max, Math.round(v * 10) / 10))
    const patch = fill ? { angle: deg, straighten: 0 } : { straighten: deg, angle: 0 }
    if (merge) slide.move(patch)
    else set(patch)
  }
  const mode = (keep: boolean) => {
    slide.done()
    setFill(keep)
    // The angle carries over; straightening stops at 45 degrees.
    if (keep && edit.straighten) set({ angle: edit.straighten, straighten: 0 })
    if (!keep && edit.angle) set({ straighten: Math.max(-45, Math.min(45, edit.angle)), angle: 0 })
  }
  const custom = !CORNER_FILLS.some(([c]) => c === edit.angleFill)
  return (
    <div className="ed-group">
      <div className="ed-tiles">
        <button type="button" onClick={() => turn(-1)}><Icon name="rotateLeft" size={22} /><span>Turn left</span></button>
        <button type="button" onClick={() => turn(1)}><Icon name="rotate" size={22} /><span>Turn right</span></button>
        <button type="button" aria-pressed={edit.flipH} onClick={() => set({ flipH: !edit.flipH })}><Icon name="flipH" size={22} /><span>Flip horizontally</span></button>
        <button type="button" aria-pressed={edit.flipV} onClick={() => set({ flipV: !edit.flipV })}><Icon name="flipV" size={22} /><span>Flip vertically</span></button>
      </div>
      <div className="batch-field">
        <span>Corners</span>
        <div className="segmented" role="group" aria-label="Corners">
          <button type="button" aria-pressed={!fill} onClick={() => mode(false)}>Crop</button>
          <button type="button" aria-pressed={fill} onClick={() => mode(true)}>Fill</button>
        </div>
      </div>
      <div className="ed-angle">
        <Slider label="Angle" value={value} min={-max} max={max} onChange={(v) => setAngle(v)} onDone={slide.done} />
        <label className="ed-angle-field">
          <input className="ed-input" type="number" inputMode="decimal" step="0.1" min={-max} max={max} aria-label="Angle in degrees" value={value}
            onChange={(e) => Number.isFinite(e.currentTarget.valueAsNumber) && setAngle(e.currentTarget.valueAsNumber)} onBlur={slide.done} />
          <span aria-hidden>°</span>
        </label>
      </div>
      <div className="ed-chips ed-chips-even" aria-label="Angle presets">
        {(fill ? [-90, -45, -15, 15, 45, 90] : [-10, -5, -1, 1, 5, 10]).map((d) => (
          <button key={d} type="button" onClick={() => setAngle(fill ? d : value + d, false)}>{fill ? `${d}°` : `${d > 0 ? '+' : ''}${d}°`}</button>
        ))}
      </div>
      {fill && (
        <div className="batch-field">
          <span>Corner colour</span>
          <div className="ed-swatches" role="radiogroup" aria-label="Corner colour">
            {CORNER_FILLS.map(([c, name]) => <button key={c} type="button" role="radio" aria-checked={edit.angleFill === c} aria-label={name}
              className={`${edit.angleFill === c ? 'on' : ''}${c.length > 7 ? ' batch-clear' : ''}`} style={c.length > 7 ? undefined : { background: c }}
              onClick={() => set({ angleFill: c })} />)}
            <label className={`ed-swatch-pick${custom ? ' on' : ''}`} title="Other colour">
              <input type="color" aria-label="Other colour" value={edit.angleFill.slice(0, 7)} onChange={(e) => slide.move({ angleFill: e.target.value })} onBlur={slide.done} />
            </label>
          </div>
        </div>
      )}
      {(value !== 0 || edit.turns || edit.flipH || edit.flipV) ? (
        <Button kind="ghost" onClick={() => set({ turns: 0, flipH: false, flipV: false, straighten: 0, angle: 0, crop: FULL, aspect: 'free', resize })}>Reset</Button>
      ) : null}
    </div>
  )
}

const SLIDERS: { key: keyof Adjust; label: string; min: number }[] = [
  { key: 'exposure', label: 'Exposure', min: -100 },
  { key: 'contrast', label: 'Contrast', min: -100 },
  { key: 'highlights', label: 'Highlights', min: -100 },
  { key: 'shadows', label: 'Shadows', min: -100 },
  { key: 'saturation', label: 'Saturation', min: -100 },
  { key: 'warmth', label: 'Warmth', min: -100 },
  { key: 'sharpness', label: 'Sharpness', min: 0 },
]

export function AdjustPanel({ edit, set }: { edit: Edit; set: Set }) {
  const slide = useSlide(set)
  return (
    <div className="ed-group">
      {SLIDERS.map((s) => (
        <Slider key={s.key} label={s.label} min={s.min} max={100} value={edit.adjust[s.key]}
          onChange={(v) => slide.move({ adjust: { ...edit.adjust, [s.key]: v } })} onDone={slide.done} />
      ))}
      <Button kind="ghost" onClick={() => set({ adjust: NO_ADJUST })}>Reset</Button>
    </div>
  )
}

// FiltersPanel shows each filter on a small copy of the picture.
export function FiltersPanel({ edit, set, src }: { edit: Edit; set: Set; src: ImageBitmap | null }) {
  const [thumbs, setThumbs] = useState<Record<string, string>>({})
  useEffect(() => {
    if (!src) return
    // A 96-pixel copy, geometry applied once, then each filter on the CPU.
    const small = document.createElement('canvas')
    const k = 96 / Math.max(src.width, src.height)
    small.width = Math.max(1, Math.round(src.width * k))
    small.height = Math.max(1, Math.round(src.height * k))
    small.getContext('2d')!.drawImage(src, 0, 0, small.width, small.height)
    const geo = document.createElement('canvas')
    drawGeometry(small, { ...edit, straighten: 0 }, geo)
    const out: Record<string, string> = {}
    for (const name of ['None', ...Object.keys(FILTERS)]) {
      const c = document.createElement('canvas')
      cpuColour(geo, effectiveAdjust({ ...edit, filter: name === 'None' ? null : name }), c)
      out[name] = c.toDataURL('image/jpeg', 0.8)
    }
    setThumbs(out)
    // Only when the picture or its geometry changes, not with the sliders.
  }, [src, edit.turns, edit.flipH, edit.flipV]) // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <div className="ed-filters" role="radiogroup" aria-label="Filters">
      {['None', ...Object.keys(FILTERS)].map((name) => {
        const on = (edit.filter ?? 'None') === name
        return (
          <button key={name} type="button" role="radio" aria-checked={on} className={on ? 'on' : ''} onClick={() => set({ filter: name === 'None' ? null : name })}>
            {thumbs[name] ? <img src={thumbs[name]} alt="" /> : <span className="ed-filter-blank" />}
            <span>{name}</span>
          </button>
        )
      })}
    </div>
  )
}

const COLOURS = ['#e53935', '#fdd835', '#43a047', '#1e88e5', '#ffffff', '#000000']
const KINDS: { kind: Pen['kind']; label: string; icon: 'arrow' | 'box' | 'text' | 'pencil' | 'redact' }[] = [
  { kind: 'arrow', label: 'Arrow', icon: 'arrow' },
  { kind: 'box', label: 'Box', icon: 'box' },
  { kind: 'text', label: 'Text', icon: 'text' },
  { kind: 'pen', label: 'Pen', icon: 'pencil' },
  { kind: 'redact', label: 'Redact', icon: 'redact' },
]

export function MarkupPanel({ pen, setPen, edit, set }: { pen: Pen; setPen: (p: Pen) => void; edit: Edit; set: Set }) {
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
          <div className="ed-swatches" role="radiogroup" aria-label="Colour">
            {COLOURS.map((c) => <button key={c} type="button" role="radio" aria-checked={pen.color === c} aria-label={c} className={pen.color === c ? 'on' : ''} style={{ background: c }} onClick={() => setPen({ ...pen, color: c })} />)}
          </div>
          <div className="ed-chips" role="radiogroup" aria-label="Width">
            {[3, 6, 12].map((w, i) => <button key={w} type="button" role="radio" aria-checked={pen.width === w} className={pen.width === w ? 'on' : ''} onClick={() => setPen({ ...pen, width: w })}>{['Thin', 'Medium', 'Thick'][i]}</button>)}
          </div>
        </>
      )}
      {(edit.shapes.length > 0 || edit.redactions.length > 0) && <Button kind="ghost" onClick={() => set({ shapes: [], redactions: [] })}>Clear all</Button>}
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
        <div className="ed-swatches" role="radiogroup" aria-label="Colour">
          {COLOURS.map((c) => <button key={c} type="button" role="radio" aria-checked={wm.color === c} aria-label={c} className={wm.color === c ? 'on' : ''} style={{ background: c }} onClick={() => put({ color: c })} />)}
        </div>
      )}
      {edit.watermark && <Button kind="ghost" onClick={() => set({ watermark: null })}>Remove watermark</Button>}
      {picking && <PickFiles title="Watermark picture" action="Use" accept={isPicture} onClose={() => setPicking(false)}
        onPick={([it]: Item[]) => { setPicking(false); put({ file: { id: it.id, name: it.name, url: urls.preview(it.path, 1024) + '&v=' + encodeURIComponent(it.etag) } }) }} />}
    </div>
  )
}

const FORMATS: { id: Format; label: string }[] = [
  { id: 'jpeg', label: 'JPEG' },
  { id: 'png', label: 'PNG' },
  { id: 'webp', label: 'WebP' },
  { id: 'avif', label: 'AVIF' },
  { id: 'gif', label: 'GIF' },
  { id: 'bmp', label: 'BMP' },
  { id: 'tiff', label: 'TIFF' },
  { id: 'ico', label: 'ICO' },
]

// limitError says what is wrong with a file size limit being typed (an
// empty field is 0 while "To a file size" is chosen); Save waits for it.
export function limitError(o: Edit['output']): string | null {
  return o.format !== 'ico' && o.maxKB !== null && !(o.maxKB >= 1) ? 'Enter a size of at least 1 KB.' : null
}

// Sizes a picture is often asked to fit under (a form's upload limit, a
// mail).
const SIZE_LIMITS = [100, 250, 500, 1024, 2048]
const kb = (n: number) => (n >= 1024 ? `${n / 1024} MB` : `${n} KB`)

// ExportPanel: the format, how it is compressed (a quality, or the most
// the file may weigh), the size it gives, the size in pixels and what of
// the picture's details is kept.
export function ExportPanel({ item, info, edit, set, plan }: { item: Item; info: PictureInfo; edit: Edit; set: Set; plan: PictureSize }) {
  const slide = useSlide(set)
  const o = edit.output
  const { width: w, height: h, source } = plan
  const est = useEstimate(item, info, edit, plan)
  const own = ownFormat(item)
  const cropW = source.width
  const box = edit.resize?.kind === 'box' ? edit.resize : null
  const icon = o.format === 'ico'
  const bySize = !icon && o.maxKB !== null
  const plain = o.format === 'gif' || o.format === 'bmp' || o.format === 'tiff' || icon
  // The engine omits EXIF and XMP in these cases. Keep the person's
  // choice for when they undo a redaction or switch back to another format.
  const details = edit.redactions.length ? 'Redacted pictures omit camera and location details.'
    : o.format === 'avif' ? 'AVIF exports omit camera and location details.'
      : plain ? `${FORMATS.find((f) => f.id === o.format)!.label} files keep no camera or location details.` : null
  return (
    <div className="ed-group">
      <div className="ed-chips ed-formats" role="radiogroup" aria-label="Format">
        {FORMATS.map((f) => <button key={f.id} type="button" role="radio" aria-checked={o.format === f.id} className={o.format === f.id ? 'on' : ''} onClick={() => set({ output: { ...o, format: f.id } })}>{f.label}{own === f.id ? ' (same)' : ''}</button>)}
      </div>
      {icon && <span className="muted">Icon sizes 16 to 256 px, squared.</span>}
      {o.format === 'gif' && <span className="muted">GIF keeps 256 colours.</span>}
      {!icon && (
        <div className="batch-field">
          <span>Compress</span>
          <div className="segmented" role="group" aria-label="Compress">
            <button type="button" aria-pressed={!bySize} onClick={() => bySize && set({ output: { ...o, maxKB: null } })}>By quality</button>
            <button type="button" aria-pressed={bySize} onClick={() => !bySize && set({ output: { ...o, maxKB: 500 } })}>To a file size</button>
          </div>
        </div>
      )}
      {bySize && (
        <>
          <Field label="Largest file (KB)" type="number" inputMode="numeric" min={1} max={1048576} value={o.maxKB || ''}
            onChange={(e) => slide.move({ output: { ...o, maxKB: numberOrNull(e.currentTarget) ?? 0 } })} onBlur={slide.done} />
          <div className="ed-chips" aria-label="File size presets">
            {SIZE_LIMITS.map((n) => <button key={n} type="button" className={o.maxKB === n ? 'on' : ''} aria-pressed={o.maxKB === n}
              onClick={() => set({ output: { ...o, maxKB: n } })}>{kb(n)}</button>)}
          </div>
        </>
      )}
      {hasQuality(o.format) && (
        <Slider label={bySize ? 'Highest quality' : 'Quality'} min={1} max={100} value={o.quality} onChange={(v) => slide.move({ output: { ...o, quality: v } })} onDone={slide.done} />
      )}
      <p className="ed-estimate" aria-live="polite" data-testid="estimate">
        {est === null ? '' : est === 'measuring' ? 'Measuring…' : est === 'failed' ? 'File size unavailable' : `${bytes(item.size)} → ${bytes(est.bytes)} · ${est.width} × ${est.height}`}
      </p>
      {limitError(o) && <div className="field-error" role="alert">{limitError(o)}</div>}
      <div className="ed-row ed-size">
        <label>Width<input type="number" min={1} max={maxSide(o.format)} inputMode="numeric" className="ed-input"
          value={sideValue(edit.resize, plan, 'width')} aria-invalid={!!plan.error}
          onChange={(e) => slide.move({ resize: setSide(edit.resize, 'width', numberOrNull(e.currentTarget)) })} onBlur={slide.done} /></label>
        <span>×</span>
        {box ? <label>Height<input type="number" min={1} max={maxSide(o.format)} inputMode="numeric" className="ed-input"
          value={box.height ?? ''} aria-invalid={!!plan.error}
          onChange={(e) => slide.move({ resize: setSide(box, 'height', numberOrNull(e.currentTarget)) })} onBlur={slide.done} /></label>
          : <span className="ed-dim" aria-label="Height">{plan.error ? '–' : h}</span>}
      </div>
      {box && <span className="muted">{FIT_NAMES[box.fit]} · Percentage presets link the two sizes again.</span>}
      <div className="ed-chips" aria-label="Size presets">
        {[1, 0.5, 0.25].map((k) => <button key={k} type="button" className={!box && !plan.error && w === Math.round(cropW * k) && h === Math.round(source.height * k) ? 'on' : ''}
          onClick={() => set({ resize: k === 1 ? null : { kind: 'percent', value: k * 100 } })}>{k * 100}%</button>)}
        {[2560, 1920, 1280].filter((p) => p < cropW).map((p) => <button key={p} type="button" className={!plan.error && w === p ? 'on' : ''}
          onClick={() => set({ resize: setSide(edit.resize, 'width', p) })}>{p}</button>)}
      </div>
      <fieldset className="ed-radios">
        <legend>Details</legend>
        {details ? <span className="muted">{details}</span> : ([['all', 'Keep all'], ['no_location', 'Remove location'], ['none', 'Remove all']] as const).map(([v, label]) => (
          <label key={v}><input type="radio" name="meta" checked={o.metadata === v} onChange={() => set({ output: { ...o, metadata: v } })} />{label}</label>
        ))}
      </fieldset>
    </div>
  )
}

// A colour the picker took: its value and where it came from.
export type Picked = { r: number; g: number; b: number; a: number }

const hex2 = (n: number) => n.toString(16).padStart(2, '0')
export const hexOf = (c: Picked) => `#${hex2(c.r)}${hex2(c.g)}${hex2(c.b)}`.toUpperCase()

// hslOf is a colour's hue, saturation and lightness, as CSS writes them.
export function hslOf({ r, g, b }: Picked): string {
  const [R, G, B] = [r / 255, g / 255, b / 255]
  const max = Math.max(R, G, B)
  const min = Math.min(R, G, B)
  const l = (max + min) / 2
  const d = max - min
  let h = 0
  let s = 0
  if (d) {
    s = d / (1 - Math.abs(2 * l - 1))
    h = max === R ? ((G - B) / d) % 6 : max === G ? (B - R) / d + 2 : (R - G) / d + 4
    h = Math.round(h * 60)
    if (h < 0) h += 360
  }
  return `hsl(${h} ${Math.round(s * 100)}% ${Math.round(l * 100)}%)`
}

// PickerPanel: the colour taken from the picture (a click or a tap on
// it, the edit applied) as HEX, RGB and HSL, each to copy, and the last
// ones taken.
export function PickerPanel({ picked, history, onChoose }: { picked: Picked | null; history: Picked[]; onChoose: (c: Picked) => void }) {
  const rows = picked ? [['HEX', hexOf(picked)], ['RGB', `rgb(${picked.r} ${picked.g} ${picked.b})`], ['HSL', hslOf(picked)]] : []
  return (
    <div className="ed-group ed-picker">
      <div className="ed-picked">
        {/* The swatch's colour is data, not a token. */}
        <span className={`ed-picked-swatch${picked ? '' : ' none'}`} style={picked ? { background: hexOf(picked) } : undefined} data-testid="picked-swatch" />
        <strong>{picked ? hexOf(picked) : 'No colour yet'}</strong>
      </div>
      {rows.map(([name, value]) => (
        <div key={name} className="ed-colour-row">
          <span>{name}</span>
          <Copy value={value} label={name} />
        </div>
      ))}
      {history.length > 0 && (
        <div className="batch-field">
          <span>Recent</span>
          <div className="ed-swatches" role="list" aria-label="Recent colours">
            {history.map((c, i) => <button key={i} type="button" role="listitem" aria-label={hexOf(c)} style={{ background: hexOf(c) }} onClick={() => onChoose(c)} />)}
          </div>
        </div>
      )}
    </div>
  )
}

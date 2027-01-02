// Batch actions on a selection of pictures (Files' selection bar; one
// picture too): resize, convert or compress, frame, watermark, turn or
// remove details, each result a copy beside its file or a new version of
// it (the old content kept as a version). The server runs the batch as a
// job through the picture engine's batch slot (internal/pictures,
// batch.go), so a long batch never slows the pictures people have open;
// this dialog starts it, shows the size the first picture would have
// while the settings change, and then the progress picture by picture.
// The settings and the request they make are batchForm.ts's.
//
// Laid out after Fluent 2 (docs/design-system.md): the tools as tabs, a
// choice of a few as a segmented control, a longer one as a dropdown,
// what most people leave alone under More options (closed), Save as
// radios; on a phone the dialog is a sheet from the bottom.
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Icon } from '../../../ui/icons'
import { Button, Dialog, ErrorText, IconButton, useAction } from '../../../ui/ui'
import { PickFiles } from '../pick'
import type { Item } from '../fapi'
import { isPicture } from './kinds'
import type { SelectionDialogProps } from '../../../shell/modules'
import { size as bytes } from '../paths'
import { ownFormat, picturesApi, type BatchState } from './api'
import { PRESETS, activePreset, convertsFormat, estimateRecipe, initialForm, request, usesOutput, type Action, type Anchor, type Form } from './batchForm'
import './editor.css'
import '../../../ui/shared.css'

const TABS: [Action, string][] = [['resize', 'Resize'], ['convert', 'Convert'], ['frame', 'Frame'], ['watermark', 'Watermark'], ['rotate', 'Turn'], ['strip', 'Details']]
const FORMATS = [['jpeg', 'JPEG'], ['png', 'PNG'], ['webp', 'WebP'], ['avif', 'AVIF'], ['gif', 'GIF'], ['bmp', 'BMP'], ['tiff', 'TIFF'], ['ico', 'ICO (icon)']] as const
const ANCHORS: Anchor[] = ['tl', 'tc', 'tr', 'cl', 'c', 'cr', 'bl', 'bc', 'br']
const ANCHOR_NAMES: Record<Anchor, string> = { tl: 'Top left', tc: 'Top', tr: 'Top right', cl: 'Left', c: 'Middle', cr: 'Right', bl: 'Bottom left', bc: 'Bottom', br: 'Bottom right' }
// The colours around a picture: transparent is kept by PNG, WebP and AVIF
// (JPEG writes it white).
const FILLS: [string, string][] = [['#ffffff', 'White'], ['#000000', 'Black'], ['#808080', 'Grey'], ['#ffffff00', 'Transparent']]
const RATIOS = [['', 'None'], ['1:1', '1:1'], ['4:5', '4:5'], ['3:2', '3:2'], ['4:3', '4:3'], ['16:9', '16:9'], ['9:16', '9:16']] as const

// Segmented is Fluent's segmented control: one of two to four choices.
function Segmented<T extends string | number>({ label, value, options, onChange }: { label: string; value: T; options: readonly (readonly [T, string])[]; onChange: (v: T) => void }) {
  return (
    <div className="batch-field">
      <span>{label}</span>
      <div className="segmented" role="tablist" aria-label={label}>
        {options.map(([v, l]) => <button key={String(v)} type="button" role="tab" aria-selected={value === v} onClick={() => onChange(v)}>{l}</button>)}
      </div>
    </div>
  )
}

// Num is a labelled number field; an empty field is null.
function Num({ label, value, onChange, min = 1, max = 30000, unit }: { label: string; value: number | null; onChange: (v: number | null) => void; min?: number; max?: number; unit?: string }) {
  return (
    <label className="batch-field">
      <span>{label}{unit ? <span className="muted"> ({unit})</span> : null}</span>
      <input className="ed-input" type="number" inputMode="numeric" min={min} max={max} value={value ?? ''}
        onChange={(e) => onChange(e.target.value === '' ? null : Number(e.target.value))} />
    </label>
  )
}

function Check({ label, checked, onChange }: { label: string; checked: boolean; onChange: (v: boolean) => void }) {
  return <label className="ed-check"><input type="checkbox" checked={checked} onChange={(e) => onChange(e.target.checked)} />{label}</label>
}

// Pick is a labelled dropdown.
function Pick<T extends string>({ label, value, options, onChange }: { label: string; value: T; options: readonly (readonly [T, string])[]; onChange: (v: T) => void }) {
  return (
    <label className="batch-field">
      <span>{label}</span>
      <select className="ed-input" value={value} onChange={(e) => onChange(e.target.value as T)}>
        {options.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
      </select>
    </label>
  )
}

// Range is a labelled slider with its value.
function Range({ label, value, min, max, unit = '', onChange }: { label: string; value: number; min: number; max: number; unit?: string; onChange: (v: number) => void }) {
  return (
    <label className="batch-field">
      <span className="ed-slider-head"><span>{label}</span><output>{value}{unit}</output></span>
      <input type="range" aria-label={label} min={min} max={max} value={value} onChange={(e) => onChange(Number(e.target.value))} />
    </label>
  )
}

// Fills is the row of colours around a picture.
function Fills({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  return (
    <div className="batch-field">
      <span>Colour</span>
      <div className="ed-swatches" role="radiogroup" aria-label="Colour">
        {FILLS.map(([c, name]) => <button key={c} type="button" role="radio" aria-checked={value === c} aria-label={name} className={`${value === c ? 'on' : ''}${c.length > 7 ? ' batch-clear' : ''}`} style={c.length > 7 ? undefined : { background: c }} onClick={() => onChange(c)} />)}
      </div>
    </div>
  )
}

// Place is the nine positions as a grid.
function Place({ label, value, onChange }: { label: string; value: Anchor; onChange: (v: Anchor) => void }) {
  return (
    <div className="batch-field">
      <span>{label}</span>
      <div className="ed-grid" role="radiogroup" aria-label={label}>
        {ANCHORS.map((p) => <button key={p} type="button" role="radio" aria-checked={value === p} aria-label={ANCHOR_NAMES[p]} className={value === p ? 'on' : ''} onClick={() => onChange(p)}><span /></button>)}
      </div>
    </div>
  )
}

function Row({ children }: { children: ReactNode }) {
  return <div className="batch-row">{children}</div>
}

export function Batch({ items, onDone, onClose }: SelectionDialogProps) {
  // A selection with pictures the engine cannot write back (HEIC, TIFF,
  // GIF, BMP) starts on JPEG: "Same" would fail for those.
  const unwritable = items.some((it) => !ownFormat(it))
  const [form, setForm] = useState<Form>(() => ({ ...initialForm, format: unwritable ? 'jpeg' : '' }))
  const set = (p: Partial<Form>) => setForm((f) => ({ ...f, ...p }))
  const [state, setState] = useState<BatchState | null>(null)
  const [picking, setPicking] = useState(false)
  const req = useMemo(() => request(form, items.map((i) => i.id)), [form, items])
  const est = useEstimate(items[0], req)
  const go = useAction(async () => { if (req) setState(await picturesApi.batch(req)) })
  // Progress, every second until it is done.
  useEffect(() => {
    if (!state || state.finished) return
    // A failed look is taken again at the next second (a new object, so
    // the effect runs).
    const t = setTimeout(() => picturesApi.batchState(state.id).then((s) => {
      setState(s)
      if (s.finished) onDone()
    }, () => setState((s) => s && { ...s })), 1000)
    return () => clearTimeout(t)
  }, [state, onDone])
  const running = !!state && !state.finished
  const a = form.action
  const output = usesOutput(form)
  const copiesOnly = convertsFormat(form)
  const preset = activePreset(form) ?? ''
  const lossless = ['png', 'gif', 'bmp', 'tiff', 'ico'].includes(form.format)
  const quality = output && !lossless && !(a === 'convert' && form.bySize)
  const formats = [['', 'Same'], ...FORMATS] as const
  return (
    <Dialog open wide title={`Edit ${items.length} picture${items.length === 1 ? '' : 's'}`} onClose={onClose}>
      {!state ? (
        <form className="stack batch" onSubmit={(e) => { e.preventDefault(); void go.run() }}>
          <div className="tabs batch-tabs" role="tablist" aria-label="Tool">
            {TABS.map(([id, label]) => <button key={id} type="button" role="tab" aria-selected={a === id} onClick={() => set({ action: id })}>{label}</button>)}
          </div>
          {a === 'resize' && (
            <>
              <Pick label="Preset" value={preset} options={[['', 'Custom'], ...PRESETS.map((p) => [p.id, p.label] as const)]}
                onChange={(id) => { const p = PRESETS.find((x) => x.id === id); if (p) set(p.patch) }} />
              <Segmented label="Size by" value={form.mode} options={[['long', 'Longest side'], ['box', 'Width and height'], ['percent', 'Percent']] as const} onChange={(v) => set({ mode: v })} />
              {form.mode === 'long' && <Num label="Longest side" unit="px" value={form.long} onChange={(v) => set({ long: v ?? 0 })} />}
              {form.mode === 'percent' && <Num label="Percent" unit="%" max={1000} value={form.percent} onChange={(v) => set({ percent: v ?? 0 })} />}
              {form.mode === 'box' && (
                <>
                  <Row>
                    <Num label="Width" unit="px" value={form.width} onChange={(v) => set({ width: v })} />
                    <Num label="Height" unit="px" value={form.height} onChange={(v) => set({ height: v })} />
                    <Pick label="Fit" value={form.fit} options={[['inside', 'Fit inside'], ['contain', 'Fit and pad'], ['cover', 'Fill and crop'], ['exact', 'Stretch']] as const} onChange={(v) => set({ fit: v })} />
                  </Row>
                  {form.fit === 'cover' && <Place label="Keep" value={form.position} onChange={(v) => set({ position: v })} />}
                  {form.fit === 'contain' && <Row><Place label="Place" value={form.position} onChange={(v) => set({ position: v })} /><Fills value={form.fill} onChange={(v) => set({ fill: v })} /></Row>}
                </>
              )}
              <Row>
                <Check label="Never enlarge" checked={form.noEnlarge} onChange={(v) => set({ noEnlarge: v })} />
                <Check label="Sharpen" checked={form.sharpen} onChange={(v) => set({ sharpen: v })} />
              </Row>
            </>
          )}
          {a === 'convert' && (
            <>
              <Pick label="Format" value={form.format} options={formats} onChange={(v) => set({ format: v })} />
              {form.format !== 'ico' && <Segmented label="Compress by" value={form.bySize ? 'size' : 'quality'} options={[['quality', 'Quality'], ['size', 'File size']] as const} onChange={(v) => set({ bySize: v === 'size' })} />}
              {form.bySize && form.format !== 'ico' && <Num label="Largest file" unit="KB" max={1048576} value={form.maxKB} onChange={(v) => set({ maxKB: v })} />}
              {form.format === 'ico' && <p className="muted">Icon sizes 16 to 256 px, squared.</p>}
            </>
          )}
          {quality && <Range label="Quality" min={1} max={100} value={form.quality} onChange={(v) => set({ quality: v })} />}
          {output && (
            <details className="batch-more">
              <summary><Icon name="chevron" size={16} />More options</summary>
              <div className="stack batch">
                {a === 'resize' && <Num label="Largest file" unit="KB" max={1048576} value={form.maxKB} onChange={(v) => set({ maxKB: v })} />}
                <Row>
                  {a === 'resize' && <Pick label="Format" value={form.format} options={formats} onChange={(v) => set({ format: v })} />}
                  <Pick label="Colours" value={form.srgb ? 'srgb' : 'keep'} options={[['keep', 'Keep profile'], ['srgb', 'sRGB']] as const} onChange={(v) => set({ srgb: v === 'srgb' })} />
                  <Pick label="Details" value={form.metadata} options={[['all', 'Keep all'], ['no_location', 'No location'], ['none', 'None']] as const} onChange={(v) => set({ metadata: v })} />
                </Row>
              </div>
            </details>
          )}
          {a === 'frame' && (
            <>
              <Pick label="Ratio" value={form.ratio} options={RATIOS} onChange={(v) => set({ ratio: v })} />
              <Range label="Border" unit=" %" min={0} max={20} value={form.border} onChange={(v) => set({ border: v })} />
              <Fills value={form.fill} onChange={(v) => set({ fill: v })} />
            </>
          )}
          {a === 'watermark' && (
            <>
              <Segmented label="Kind" value={form.markFile ? 'picture' : 'text'} options={[['text', 'Text'], ['picture', 'Picture']] as const}
                onChange={(v) => (v === 'picture' ? setPicking(true) : set({ markFile: null }))} />
              {form.markFile
                ? <div className="ed-row"><Icon name="image" size={18} /><span className="ed-file">{form.markFile.name}</span><IconButton icon="x" label="Remove picture" onClick={() => set({ markFile: null })} /></div>
                : <label className="batch-field"><span>Text</span><input className="ed-input" value={form.text} maxLength={200} onChange={(e) => set({ text: e.target.value })} /></label>}
              <Row>
                {form.markAnchor !== 'tile' && <Place label="Position" value={form.markAnchor} onChange={(v) => set({ markAnchor: v })} />}
                <Check label="Repeat across" checked={form.markAnchor === 'tile'} onChange={(v) => set({ markAnchor: v ? 'tile' : 'br' })} />
              </Row>
              <Row>
                <Range label="Size" unit=" %" min={2} max={100} value={Math.round(form.markSize * 100)} onChange={(v) => set({ markSize: v / 100 })} />
                <Range label="Opacity" unit=" %" min={5} max={100} value={Math.round(form.markOpacity * 100)} onChange={(v) => set({ markOpacity: v / 100 })} />
              </Row>
              {picking && <PickFiles title="Watermark picture" action="Use" accept={isPicture} onClose={() => setPicking(false)}
                onPick={([it]: Item[]) => { setPicking(false); set({ markFile: { id: it.id, name: it.name } }) }} />}
            </>
          )}
          {a === 'rotate' && (
            <>
              <Segmented label="Turn by" value={form.turnBy} options={[['quarter', 'Quarter turns'], ['angle', 'Any angle']] as const} onChange={(v) => set({ turnBy: v })} />
              {form.turnBy === 'quarter'
                ? <Segmented label="Turn" value={form.turns} options={[[1, 'Right'], [3, 'Left'], [2, 'Upside down']] as const} onChange={(v) => set({ turns: v })} />
                : <Row>
                  <Num label="Angle" unit="°" min={-180} max={180} value={form.angle} onChange={(v) => set({ angle: v ?? 0 })} />
                  <Fills value={form.fill} onChange={(v) => set({ fill: v })} />
                </Row>}
            </>
          )}
          {a === 'strip' && <Segmented label="Remove" value={form.strip} options={[['no_location', 'Location'], ['none', 'All details']] as const} onChange={(v) => set({ strip: v })} />}
          <fieldset className="choice">
            <legend>Save</legend>
            <label><input type="radio" name="batch-save" checked={copiesOnly || form.copy} onChange={() => set({ copy: true })} />As copies</label>
            <label><input type="radio" name="batch-save" checked={!copiesOnly && !form.copy} disabled={copiesOnly} onChange={() => set({ copy: false })} />Replace</label>
          </fieldset>
          {output && <p className="ed-estimate" aria-live="polite" data-testid="estimate">{est}</p>}
          <ErrorText error={go.error} />
          <div className="actions">
            <Button kind="ghost" type="button" onClick={onClose}>Cancel</Button>
            <Button kind="primary" type="submit" busy={go.busy} disabled={!req}>Start</Button>
          </div>
        </form>
      ) : (
        <div className="stack batch">
          <progress max={state.total} value={state.done + state.failed} aria-label="Progress" />
          <p className="muted" data-testid="batch-count">{state.done + state.failed} of {state.total}{state.failed ? ` · ${state.failed} failed` : ''}</p>
          <ul className="batch-items">
            {state.items.map((it) => (
              <li key={it.file} className={it.error ? 'failed' : it.done ? 'done' : ''}>
                <span className="batch-name">{it.name}</span>
                <span className="batch-state">{it.error ?? (it.done ? 'Done' : running ? '…' : '')}</span>
              </li>
            ))}
          </ul>
          <div className="actions"><Button kind={running ? 'ghost' : 'primary'} onClick={onClose}>{running ? 'Hide' : 'Close'}</Button></div>
        </div>
      )}
    </Dialog>
  )
}

// useEstimate renders the first picture as the batch would (a pause
// after the last change first, so typing a size asks once) and says what
// it gives: "4.1 MB → 380 KB · 1920 × 1280". Empty while the form is
// incomplete or when the estimate fails (the batch itself says why).
function useEstimate(first: SelectionDialogProps['items'][number] | undefined, req: ReturnType<typeof request>): string {
  const [text, setText] = useState('')
  const key = req && first ? JSON.stringify(estimateRecipe(req, ownFormat(first))) : ''
  useEffect(() => {
    if (!key || !first) { setText(''); return }
    let live = true
    setText('…')
    const t = setTimeout(() => {
      picturesApi.estimate(first.id, JSON.parse(key)).then(
        (r) => live && setText(`${bytes(first.size)} → ${bytes(r.bytes)} · ${r.width} × ${r.height}`),
        () => live && setText(''))
    }, 600)
    return () => { live = false; clearTimeout(t) }
  }, [first, key])
  return text
}

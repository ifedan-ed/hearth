// The controls the picture editor's tools and the collage share: a slider
// with its value, a row of colours, and one of two to four choices.
import '../../../ui/shared.css'

// Slider is a labelled range with its value; a double click resets it (to 0, or the
// least it can be).
export function Slider({ label, value, min, max, onChange, onDone }: { label: string; value: number; min: number; max: number; onChange: (v: number) => void; onDone?: () => void }) {
  return (
    <label className="ed-slider">
      <span className="ed-slider-head"><span>{label}</span><output>{value > 0 && min < 0 ? `+${value}` : value}</output></span>
      <input type="range" aria-label={label} min={min} max={max} step={1} value={value} onChange={(e) => onChange(Number(e.target.value))}
        onPointerUp={onDone} onKeyUp={onDone} onDoubleClick={() => { onChange(Math.max(0, min)); onDone?.() }} />
    </label>
  )
}

export const COLOURS = ['#e53935', '#fdd835', '#43a047', '#1e88e5', '#ffffff', '#000000']

// Colours is COLOURS to choose from. onOther, when given, adds any other
// colour; it is told of each while one is being chosen.
export function Colours({ label, value, onChange, onOther, onDone }: { label: string; value: string; onChange: (c: string) => void; onOther?: (c: string) => void; onDone?: () => void }) {
  return (
    <div className="ed-swatches" role="radiogroup" aria-label={label}>
      {COLOURS.map((c) => <button key={c} type="button" role="radio" aria-checked={value === c} aria-label={c} className={value === c ? 'on' : ''} style={{ background: c }} onClick={() => onChange(c)} />)}
      {onOther && <label className={`ed-swatch-pick${COLOURS.includes(value) ? '' : ' on'}`}><input type="color" aria-label="Other colour" value={value} onChange={(e) => onOther(e.target.value)} onBlur={onDone} /></label>}
    </div>
  )
}

export function Choice<T extends string | number>({ label, value, options, onChange }: { label: string; value: T; options: readonly (readonly [T, string])[]; onChange: (v: T) => void }) {
  return (
    <div className="ed-choice">
      <span>{label}</span>
      <div className="segmented" role="tablist" aria-label={label}>
        {options.map(([v, name]) => <button key={v} type="button" role="tab" aria-selected={value === v} onClick={() => onChange(v)}>{name}</button>)}
      </div>
    </div>
  )
}

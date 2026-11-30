// The reader's text and display settings: a popover under its own button
// in the bar (a sheet from the bottom on a phone), never over the bar's
// other buttons. Every change applies at once; a press outside, Escape or
// a phone's back closes it, so there is no Done. A PDF has the theme and,
// where the bar has no room for it, its zoom; a book also its size,
// typeface, line spacing, margins, column width and scroll or pages.
import { useRef, useState, type ComponentProps, type ReactNode } from 'react'
import { useDismiss } from '../../lib/dismiss'
import { IconButton } from '../../ui/ui'
import type { ReaderSettings } from './api'
import { ZoomControl } from './Zoom'

type Props = {
  settings: ReaderSettings
  epub: boolean
  // zoom: a PDF's zoom control, when it is here rather than in the bar.
  zoom?: ComponentProps<typeof ZoomControl>
  onChange: (p: Partial<ReaderSettings>) => void
}

// Auto follows Hearth's light or dark (everyone's default).
const THEMES = [['auto', 'Auto'], ['light', 'Light'], ['sepia', 'Sepia'], ['dark', 'Dark']] as const
const FACES = [['original', 'Original'], ['literata', 'Literata'], ['sans', 'Sans serif'], ['atkinson', 'Atkinson']] as const
const LEADING = { min: 1.2, max: 2.2, step: 0.15, normal: 1.65 }

// Display is the bar's Text and display button and, while open, its
// popover. The button and the popover share one wrapper, which is what
// "outside" means for closing.
export function Display(props: Props) {
  const [open, setOpen] = useState(false)
  const wrap = useRef<HTMLSpanElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  useDismiss(open, () => setOpen(false), wrap, button)
  return (
    <span className="reader-display-wrap" ref={wrap}>
      <IconButton ref={button} icon="textSize" label="Text and display" aria-expanded={open} aria-haspopup="dialog" onClick={() => setOpen(!open)} />
      {open && <Panel {...props} />}
    </span>
  )
}

function Panel({ settings, epub, zoom, onChange }: Props) {
  const leading = settings.lineHeight ?? LEADING.normal
  const round = (n: number) => Math.round(n * 100) / 100
  return (
    <div className="reader-display" role="dialog" aria-label="Text and display" data-surface="popover">
      <div className="reader-themes" role="radiogroup" aria-label="Theme">
        {THEMES.map(([t, name]) => (
          <button key={t} role="radio" aria-checked={settings.theme === t} aria-label={name} title={name} className={`reader-swatch t-${t}`} onClick={() => onChange({ theme: t })}>{t === 'auto' ? <><span>A</span><span>a</span></> : 'Aa'}</button>
        ))}
      </div>
      {epub
        ? <Stepper label="Text size" value={String(settings.fontSize)}
          less={{ label: 'Smaller text', glyph: <span className="reader-a small">A</span>, off: settings.fontSize <= 12, run: () => onChange({ fontSize: settings.fontSize - 1 }) }}
          more={{ label: 'Larger text', glyph: <span className="reader-a large">A</span>, off: settings.fontSize >= 32, run: () => onChange({ fontSize: settings.fontSize + 1 }) }} />
        : zoom && <Group label="Zoom"><ZoomControl {...zoom} /></Group>}
      {epub && <>
        <Group label="Font">
          <div className="reader-faces" role="radiogroup" aria-label="Font">
            {FACES.map(([f, name]) => (
              <button key={f} role="radio" aria-checked={(settings.face ?? 'original') === f} className="reader-face" onClick={() => onChange({ face: f })}>{name}</button>
            ))}
          </div>
        </Group>
        <Stepper label="Line spacing" value={leading.toFixed(2)}
          less={{ label: 'Less line spacing', icon: 'zoomOut', off: leading <= LEADING.min, run: () => onChange({ lineHeight: round(leading - LEADING.step) }) }}
          more={{ label: 'More line spacing', icon: 'zoomIn', off: leading >= LEADING.max, run: () => onChange({ lineHeight: round(leading + LEADING.step) }) }} />
        <Choice label="Margins" value={settings.margins ?? 'normal'} options={[['small', 'Small'], ['normal', 'Normal'], ['large', 'Large']]} onPick={(m) => onChange({ margins: m })} />
        <Choice label="Width" value={settings.width} options={[['narrow', 'Narrow'], ['normal', 'Normal'], ['wide', 'Wide']]} onPick={(w) => onChange({ width: w })} />
        <Choice label="Layout" value={settings.flow ?? 'scroll'} options={[['scroll', 'Scroll'], ['pages', 'Pages']]} onPick={(f) => onChange({ flow: f })} />
      </>}
    </div>
  )
}

// Group is a named row of the popover: a quiet caption and its control.
function Group({ label, children }: { label: string; children: ReactNode }) {
  return <div className="reader-display-group"><span className="reader-display-label">{label}</span>{children}</div>
}

type Step = { label: string; off: boolean; run: () => void } & ({ glyph: ReactNode; icon?: never } | { icon: 'zoomIn' | 'zoomOut'; glyph?: never })

// Stepper is a value with a button either side: one pill, the value in
// the middle (announced as it changes).
function Stepper({ label, value, less, more }: { label: string; value: string; less: Step; more: Step }) {
  const button = (s: Step) => s.icon
    ? <IconButton icon={s.icon} label={s.label} disabled={s.off} onClick={s.run} />
    : <button className="icon-btn" aria-label={s.label} title={s.label} disabled={s.off} onClick={s.run}>{s.glyph}</button>
  return (
    <Group label={label}>
      <div className="reader-stepper" role="group" aria-label={label}>
        {button(less)}
        <span className="reader-stepper-value" aria-live="polite">{value}</span>
        {button(more)}
      </div>
    </Group>
  )
}

// Choice is one of a few words, as a segmented control.
function Choice<T extends string>({ label, value, options, onPick }: { label: string; value: T; options: [T, string][]; onPick: (v: T) => void }) {
  return (
    <Group label={label}>
      <div className="reader-segments" role="radiogroup" aria-label={label}>
        {options.map(([v, name]) => (
          <button key={v} role="radio" aria-checked={value === v} onClick={() => onPick(v)}>{name}</button>
        ))}
      </div>
    </Group>
  )
}

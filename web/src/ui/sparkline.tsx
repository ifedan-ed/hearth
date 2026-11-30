// Sparkline: a small line of recent values with no axes, under a figure
// that says the latest (docs/design-system.md, "Sparklines"). An SVG with
// a fixed view box stretched to its box, the line drawn at the same width
// whatever the stretch (non-scaling stroke); colours from the tokens in
// sparkline.css, never from script. Administration, System uses it.
import './sparkline.css'

const W = 120
const H = 32

export function Sparkline({ values, label, max, tone = 'accent' }: {
  // values, oldest first; fewer than two draw an empty box of the same
  // size, so a card does not jump when the second point comes.
  values: number[]
  // label names the line for screen readers ("Processors, last hour").
  label: string
  // max fixes the top of the scale (100 for a percentage); without it the
  // largest value is the top.
  max?: number
  tone?: 'accent' | 'warn'
}) {
  const top = Math.max(max ?? 0, ...values, 1e-9)
  const step = values.length > 1 ? W / (values.length - 1) : 0
  const pts = values.map((v, i) => `${(i * step).toFixed(1)},${(H - 1 - (Math.max(0, v) / top) * (H - 2)).toFixed(1)}`)
  return (
    <svg className={`sparkline sparkline-${tone}`} viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" role="img" aria-label={label}>
      {pts.length > 1 && (
        <>
          <polygon className="sparkline-area" points={`0,${H} ${pts.join(' ')} ${W},${H}`} />
          <polyline className="sparkline-line" points={pts.join(' ')} vectorEffect="non-scaling-stroke" />
        </>
      )}
    </svg>
  )
}

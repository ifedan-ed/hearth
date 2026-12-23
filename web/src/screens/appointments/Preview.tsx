// What visitors will see, beside the editor: the public page itself as
// the server draws it (GET /appointments/preview), from what is in the
// editor and not yet saved, a moment after typing rests. The answer has a
// policy of its own (no script) and nothing in it can be pressed; the
// frame is no stop for Tab. The next page loads behind the one shown and
// takes its place, at the same scroll position, only once it is drawn, so
// the preview never blinks or jumps while someone types. (The frame keeps
// Hearth's origin for that position alone; it still runs no script.)
import { useEffect, useRef, useState } from 'react'

const steps = [['time', 'Time'], ['details', 'Details'], ['done', 'Booked']] as const

export function Preview({ draft }: { draft: string }) {
  const [step, setStep] = useState<string>('time')
  const [rested, setRested] = useState(draft)
  const [shown, setShown] = useState('')
  const frame = useRef<HTMLIFrameElement>(null)
  useEffect(() => {
    const t = setTimeout(() => setRested(draft), 300)
    return () => clearTimeout(t)
  }, [draft])
  const wanted = `/api/v1/appointments/preview?${new URLSearchParams({ step, draft: rested })}`
  const stepOf = (src: string) => new URLSearchParams(src.split('?')[1]).get('step')
  const arrived = (next: HTMLIFrameElement) => {
    if (stepOf(shown) === step) next.contentWindow?.scrollTo({ top: frame.current?.contentWindow?.scrollY ?? 0, behavior: 'instant' })
    setShown(wanted)
  }
  return (
    <div className="appt-preview" data-surface="card">
      <div className="tabs" role="tablist" aria-label="Preview">
        {steps.map(([id, name]) => <button key={id} type="button" role="tab" aria-selected={step === id} onClick={() => setStep(id)}>{name}</button>)}
      </div>
      <div className="appt-frames">
        {[...new Set([shown, wanted])].filter(Boolean).map((src) => src === shown
          ? <iframe key={src} ref={frame} src={src} title="Preview of the booking page" sandbox="allow-same-origin" tabIndex={-1} />
          : <iframe key={src} src={src} title="Next preview" className="appt-next" aria-hidden sandbox="allow-same-origin" tabIndex={-1} onLoad={(e) => arrived(e.currentTarget)} />)}
      </div>
    </div>
  )
}

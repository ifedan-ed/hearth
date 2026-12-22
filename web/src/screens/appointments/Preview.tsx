// What visitors will see, beside the editor: the public page itself as
// the server draws it (GET /appointments/preview), from what is in the
// editor and not yet saved, a moment after typing rests. The answer has a
// policy of its own (no script) and nothing in it can be pressed; the
// frame is no stop for Tab.
import { useEffect, useState } from 'react'

const steps = [['time', 'Time'], ['details', 'Details'], ['done', 'Booked']] as const

export function Preview({ draft }: { draft: string }) {
  const [step, setStep] = useState<string>('time')
  const [shown, setShown] = useState(draft)
  useEffect(() => {
    const t = setTimeout(() => setShown(draft), 500)
    return () => clearTimeout(t)
  }, [draft])
  return (
    <div className="appt-preview" data-surface="card">
      <div className="tabs" role="tablist" aria-label="Preview">
        {steps.map(([id, name]) => <button key={id} type="button" role="tab" aria-selected={step === id} onClick={() => setStep(id)}>{name}</button>)}
      </div>
      <iframe src={`/api/v1/appointments/preview?${new URLSearchParams({ step, draft: shown })}`} title="Preview of the booking page" sandbox="" tabIndex={-1} />
    </div>
  )
}

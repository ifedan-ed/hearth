// The end date of something already made (a public link, an end-to-end
// link), which is saved as it is chosen.
import { useState } from 'react'

// EndDate saves a whole date that may be chosen, never the empty value the
// field has while a part of its date is typed anew: taking the end away is
// its caller's own button. Left half typed, it shows the saved date again.
export function EndDate({ label, value, min, onSave }: { label: string; value: string; min: string; onSave: (day: string) => void }) {
  const [typed, setTyped] = useState<string | null>(null)
  return (
    <input type="date" aria-label={label} value={typed ?? value} min={min} onBlur={() => setTyped(null)}
      onChange={(e) => {
        const day = e.target.value
        setTyped(day)
        if (day >= min && day !== value) onSave(day)
      }} />
  )
}

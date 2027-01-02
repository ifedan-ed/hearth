// Copying: the function, and a secret shown with its button. Not in ui.tsx,
// which is on the first page, where nothing is copied.
import { useState } from 'react'
import { IconButton, toast } from './ui'

// copyText copies and tells whether it did, saying "Not copied" when not:
// there is no clipboard at all over plain http, and the browser may refuse.
export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    toast('Not copied')
    return false
  }
}

// Copy shows a secret with a button that copies it.
export function Copy({ value, label }: { value: string; label: string }) {
  const [done, setDone] = useState(false)
  return (
    <div className="copy">
      <code aria-label={label}>{value}</code>
      <IconButton icon={done ? 'check' : 'copy'} label={done ? 'Copied' : 'Copy'} onClick={async () => {
        if (!(await copyText(value))) return
        setDone(true)
        setTimeout(() => setDone(false), 1500)
      }} />
    </div>
  )
}

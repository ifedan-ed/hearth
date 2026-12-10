// The one choice of what a certificate signature's box shows besides the
// picture: the signer's name and the date ("Digitally signed by …,
// Date: …", the engine's standard layout), or the picture alone. Off, the
// certificate, the signing time and the timestamp still travel inside the
// signature, where a PDF reader's signature panel shows them; only the
// words drawn on the page go. Acrobat splits this into name, date and
// labels; one switch is all people ask for here.
//
// The last choice is remembered per browser (localStorage), as the signing
// link is also opened signed out, by people with no Hearth account.
import { useState } from 'react'

const KEY = 'hearth.signing.nameDate'

/** Whether the name and date are shown (true unless last turned off), and its setter, which remembers. */
export function useNameDate(): [boolean, (on: boolean) => void] {
  const [on, setOn] = useState(() => {
    try { return localStorage.getItem(KEY) !== 'off' } catch { return true }
  })
  const set = (v: boolean) => {
    setOn(v)
    try { localStorage.setItem(KEY, v ? 'on' : 'off') } catch { /* private mode: this page alone */ }
  }
  return [on, set]
}

/** The switch itself, as signing screens show it. */
export function NameDateSwitch({ on, onChange }: { on: boolean; onChange: (on: boolean) => void }) {
  return (
    <label className="sign-radio">
      <input type="checkbox" checked={on} onChange={(e) => onChange(e.target.checked)} />
      <span>Show name and date on the signature</span>
    </label>
  )
}

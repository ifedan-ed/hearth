// Controls that no screen of the first page has (ui.tsx is part of it).
import { useId, useState } from 'react'
import { Icon } from './icons'
import type { FieldProps } from './ui'

// PasswordField is a password box with a button to show what was typed
// (and hide it again): a mistyped password is seen instead of guessed at.
// The box stays one input, so password managers and passkey autofill
// treat it as any other.
export function PasswordField({ label, id, className, ...rest }: Omit<FieldProps, 'type' | 'error'>) {
  const auto = useId()
  const fid = id ?? auto
  const [shown, setShown] = useState(false)
  return (
    <div className={`field field-secret${className ? ' ' + className : ''}`}>
      <label htmlFor={fid}>{label}</label>
      <div className="field-secret-box">
        <input id={fid} type={shown ? 'text' : 'password'} {...rest} />
        <button type="button" className="icon-btn" aria-label={shown ? 'Hide password' : 'Show password'} aria-pressed={shown} onClick={() => setShown(!shown)}>
          <Icon name={shown ? 'eyeOff' : 'eye'} size={18} />
        </button>
      </div>
    </div>
  )
}

// PhoneNote stands where editing is limited on a phone (the PDF
// workspace's edit tools): a few words, shown only on a
// touch phone (styles.css), never blocking anything and never on a screen
// that only shows (docs/design.md, "Phone").
export function PhoneNote() {
  return <span className="phone-note">Best on a computer</span>
}

// Typed is a field for a value that is not its text (a number, a list of
// file types): what is typed stays as typed while the field is in use
// ("1.", "-", "pdf, "), the value follows whenever the text reads as one,
// and leaving the field shows the value.
import { useState, type InputHTMLAttributes } from 'react'

type Props<T> = Omit<InputHTMLAttributes<HTMLInputElement>, 'value' | 'onChange'> & {
  value: T; show: (v: T) => string
  /** The value a text gives; null when it gives none yet. */
  read: (text: string) => T | null
  onChange: (v: T) => void
}

export function Typed<T>({ value, show, read, onChange, onBlur, ...rest }: Props<T>) {
  const [text, setText] = useState<string | null>(null)
  return (
    <input {...rest} value={text ?? show(value)} onBlur={(e) => { setText(null); onBlur?.(e) }}
      onChange={(e) => {
        setText(e.target.value)
        const v = read(e.target.value)
        if (v !== null) onChange(v)
      }} />
  )
}

/** A number, with a point or a comma; an empty field is no number. */
export function readNumber(text: string): number | undefined | null {
  if (text.trim() === '') return undefined
  const n = Number(text.trim().replace(',', '.'))
  return Number.isFinite(n) ? n : null
}

/** A whole number from 1 to most. */
export const readWhole = (most: number) => (text: string) => {
  const n = Math.trunc(Number(text))
  return n >= 1 ? Math.min(most, n) : null
}

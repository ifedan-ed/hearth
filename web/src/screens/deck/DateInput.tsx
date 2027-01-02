// DateInput is a date (or date and time, or time) field that saves as it is set.
// The browser's field says '' while a part of it is missing, and a year
// being typed passes through 0002, 0020 and 0202: neither is a date anyone
// meant, so neither is passed on. What is typed stays on screen until the
// field is left; an unfinished date then goes back to the one that stands
// (taking a date away is a button of its own beside the field). A time left
// empty is taken away: nothing beside the field does that.
import { useState, type InputHTMLAttributes } from 'react'

type Props = Omit<InputHTMLAttributes<HTMLInputElement>, 'value' | 'onChange' | 'onBlur'> & { value: string; onDate: (v: string) => void }

export function DateInput({ value, onDate, ...rest }: Props) {
  const [typed, setTyped] = useState<string | null>(null)
  const time = rest.type === 'time'
  return (
    <input {...rest} value={typed ?? value} onBlur={(e) => {
      if (time && typed === '' && value && !e.target.validity.badInput) onDate('')
      setTyped(null)
    }} onChange={(e) => {
      setTyped(e.target.value)
      if (time ? e.target.value : wholeDate(e.target.value)) onDate(e.target.value)
    }} />
  )
}

// wholeDate: a date with all its parts and a year of four digits.
export const wholeDate = (v: string) => /^[1-9]\d{3}-/.test(v)

// localTime writes a time as a datetime-local field wants it (its year
// always of four digits: the field shows nothing otherwise).
export function localTime(iso: string): string {
  const d = new Date(iso)
  const p = (n: number, to = 2) => String(n).padStart(to, '0')
  return `${p(d.getFullYear(), 4)}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}

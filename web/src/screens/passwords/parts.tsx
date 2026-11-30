// Small pieces every Passwords view shares: an item's picture, a value
// row with reveal and copy, the live one-time code, the strength bar.
import { useEffect, useState, type ReactNode } from 'react'
import { Icon, type IconName } from '../../ui/icons'
import { IconButton, toast } from '../../ui/ui'
import { copySecret } from './bw/clipboard'
import { strength } from './bw/generate'
import { CARD, hostOf, IDENTITY, NOTE, type Item } from './bw/model'
import { code, parseTotp, remaining } from './bw/totp'
import { current, touch } from './session'

export const TYPE_ICON: Record<number, IconName> = { 1: 'key', 2: 'note', 3: 'creditCard', 4: 'idCard' }

// ItemPicture is a tile with the item's type icon, or for a login the
// first letter of its space in a colour from the space's name (no icons are
// fetched from elsewhere: the page loads nothing from other spaces).
export function ItemPicture({ item, size = 36 }: { item: Item; size?: number }) {
  const host = item.login?.uris[0] ? hostOf(item.login.uris[0].uri).replace(/^www\./, '') : ''
  if (item.type === NOTE || item.type === CARD || item.type === IDENTITY || !host) {
    return <span className="pw-pic" style={{ width: size, height: size }} aria-hidden><Icon name={TYPE_ICON[item.type]} size={Math.round(size * 0.55)} /></span>
  }
  const hue = [...host].reduce((h, c) => (h * 31 + c.charCodeAt(0)) % 360, 11)
  return (
    <span className="pw-pic pw-pic-letter" style={{ width: size, height: size, fontSize: size * 0.45, background: `hsl(${hue} 42% 40%)` }} aria-hidden>
      {host[0].toUpperCase()}
    </span>
  )
}

// copy puts a value on the clipboard, cleared after the person's setting.
export async function copy(value: string, what: string) {
  touch()
  try {
    await copySecret(value, current().state?.settings.clipboardSeconds ?? 30)
    toast(`${what} copied`)
  } catch {
    toast('Copying was refused by the browser')
  }
}

// ValueRow is one field of an item: its label, the value (hidden behind
// dots when secret, until revealed), and copy.
export function ValueRow({ label, value, secret, mono, href, extra }: { label: string; value: string; secret?: boolean; mono?: boolean; href?: string; extra?: ReactNode }) {
  const [shown, setShown] = useState(false)
  if (!value) return null
  const text = secret && !shown ? '•'.repeat(Math.min(12, Math.max(8, value.length))) : value
  return (
    <div className="pw-row">
      <div className="pw-row-main">
        <div className="pw-row-label">{label}</div>
        {href ? (
          <a className="pw-row-value" href={href} target="_blank" rel="noopener noreferrer">{text}</a>
        ) : (
          <div className={`pw-row-value${mono || secret ? ' mono' : ''}`} data-secret={secret ? (shown ? 'shown' : 'hidden') : undefined}>{text}</div>
        )}
      </div>
      <div className="pw-row-actions">
        {extra}
        {secret && <IconButton icon={shown ? 'eyeOff' : 'eye'} label={shown ? `Hide ${label.toLowerCase()}` : `Show ${label.toLowerCase()}`} onClick={() => { touch(); setShown(!shown) }} />}
        {href && <a className="icon-btn" href={href} target="_blank" rel="noopener noreferrer" aria-label={`Open ${value}`} title="Open"><Icon name="openInNew" /></a>}
        <IconButton icon="copy" label={`Copy ${label.toLowerCase()}`} onClick={() => void copy(value, label)} />
      </div>
    </div>
  )
}

// TotpRow shows the current one-time code, refreshed as it changes, with
// a ring that empties until the next.
export function TotpRow({ secret }: { secret: string }) {
  const t = parseTotp(secret)
  const [now, setNow] = useState(() => Date.now())
  const [value, setValue] = useState('')
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(id)
  }, [])
  const step = t ? Math.floor(now / 1000 / t.period) : 0
  useEffect(() => {
    if (t) void code(t, now).then(setValue)
    // A new code only when the step changes, not every second.
  }, [secret, step])
  if (!t) return <ValueRow label="Authenticator key" value={secret} secret mono />
  const left = remaining(t, now)
  const shown = value.length === 6 ? `${value.slice(0, 3)} ${value.slice(3)}` : value
  const r = 9, c = 2 * Math.PI * r
  return (
    <div className="pw-row">
      <div className="pw-row-main">
        <div className="pw-row-label">One-time code</div>
        <div className="pw-totp">
          <span className="pw-totp-code mono" aria-live="polite">{shown}</span>
          <span className={`pw-totp-ring${left <= 5 ? ' ending' : ''}`} title={`${left} s`} aria-label={`${left} seconds left`}>
            <svg width="24" height="24" viewBox="0 0 24 24" aria-hidden>
              <circle cx="12" cy="12" r={r} className="track" />
              <circle cx="12" cy="12" r={r} className="left" strokeDasharray={c} strokeDashoffset={c * (1 - left / t.period)} />
            </svg>
            <span>{left}</span>
          </span>
        </div>
      </div>
      <div className="pw-row-actions">
        <IconButton icon="copy" label="Copy one-time code" onClick={() => void copy(value, 'Code')} />
      </div>
    </div>
  )
}

// Strength is the bar under a password field.
export function Strength({ password }: { password: string }) {
  if (!password) return null
  const s = strength(password)
  const level = { Weak: 1, Fair: 2, Good: 3, Strong: 4 }[s.label]
  return (
    <div className={`pw-strength l${level}`} aria-label={`Strength: ${s.label}`}>
      <span className="pw-strength-bar"><span style={{ width: `${level * 25}%` }} /></span>
      <span className="pw-strength-label">{s.label}</span>
    </div>
  )
}


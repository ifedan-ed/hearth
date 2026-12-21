// The app's controls, so every screen looks and behaves the same.
import { useEffect, useId, useRef, useState, type ButtonHTMLAttributes, type InputHTMLAttributes, type ReactNode, type Ref } from 'react'
import { ApiError } from '../api/client'
import { Icon, type IconName } from './icons'
import { NavToggle } from './layout'
import { useBackCloses } from '../lib/viewport'

type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & {
  kind?: 'primary' | 'secondary' | 'danger' | 'ghost'
  icon?: IconName
  busy?: boolean
  ref?: Ref<HTMLButtonElement>
}

export function Button({ kind = 'secondary', icon, busy, children, className, disabled, ...rest }: ButtonProps) {
  return (
    <button className={`btn btn-${kind}${className ? ' ' + className : ''}`} disabled={disabled || busy} aria-busy={busy} {...rest}>
      {icon && <Icon name={icon} size={18} />}
      {children && <span>{children}</span>}
    </button>
  )
}

// filled draws the icon's filled form, for a button showing a state that is
// on (a starred conversation's star).
export function IconButton({ icon, label, filled, ...rest }: ButtonHTMLAttributes<HTMLButtonElement> & { icon: IconName; label: string; filled?: boolean; ref?: Ref<HTMLButtonElement> }) {
  return (
    <button className="icon-btn" aria-label={label} title={label} {...rest}>
      <Icon name={icon} filled={filled} />
    </button>
  )
}

// Switch is an on/off setting (role switch, styles.css .switch): one for
// every screen (Administration and Passwords each had their own).
export function Switch({ checked, onChange, label, disabled }: { checked: boolean; onChange: (v: boolean) => void; label: string; disabled?: boolean }) {
  return (
    <button type="button" role="switch" aria-checked={checked} aria-label={label} className="switch" disabled={disabled} onClick={() => onChange(!checked)}>
      <span />
    </button>
  )
}

type FieldProps = InputHTMLAttributes<HTMLInputElement> & { label: string; error?: string; ref?: Ref<HTMLInputElement> }

export function Field({ label, error, id, className, ...rest }: FieldProps) {
  const auto = useId()
  const fid = id ?? auto
  return (
    <div className={`field${className ? ' ' + className : ''}`}>
      <label htmlFor={fid}>{label}</label>
      <input id={fid} aria-invalid={error ? true : undefined} {...rest} />
      {error && <div className="field-error" role="alert">{error}</div>}
    </div>
  )
}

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

// ErrorText shows what went wrong with the last action, if anything.
export function ErrorText({ error }: { error: unknown }) {
  if (!error) return null
  const msg = error instanceof ApiError ? error.message : 'Something went wrong'
  return <div className="error-text" role="alert">{msg}</div>
}

// useAction runs an async action, tracking busy and its error.
export function useAction<A extends unknown[]>(fn: (...args: A) => Promise<unknown>) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const run = async (...args: A) => {
    setBusy(true)
    setError(null)
    try {
      await fn(...args)
      return true
    } catch (e) {
      setError(e)
      return false
    } finally {
      setBusy(false)
    }
  }
  return { run, busy, error, setError }
}

// sheetStyles makes sure the phone's sheets (ui/sheet.css) are on the
// page when a dialog opens. They come with the header's idle chunk, built
// into its stylesheet (shell/menus.css), never on the first page; a
// dialog opened before that fetches them itself. Asked at the first open,
// not when a dialog mounts: the Shell always holds one (the password
// question), so a mount-time fetch was one more request on every screen,
// before the idle chunk could bring them (performance.md, "Home's
// requests"). --sheet-in is sheet.css's mark that its rules are in.
let sheetAsked = false
function sheetStyles() {
  if (sheetAsked) return
  sheetAsked = true
  if (!getComputedStyle(document.documentElement).getPropertyValue('--sheet-in')) void import('./sheet.css')
}

// showAt shows the dialog whose header just mounted. It is the header's
// ref, so it runs in the commit, after the header and before anything in
// the dialog's body mounts (React attaches refs and gives autoFocus its
// focus in one pass over the tree, in order). So a control in the body
// marked autoFocus mounts in a dialog that is already shown, and takes
// the focus. Shown from an effect instead, the dialog was still closed
// when React focused that control, which does nothing on a hidden
// control, and showModal() then gave the focus to the first button,
// Close: typing into a dialog that opens on a field went nowhere
// (2026-12-10, the Copilot's Rename). copilot-chat.spec holds this.
function showAt(head: HTMLElement | null) {
  const d = head?.parentElement as HTMLDialogElement | null
  if (d && !d.open) d.showModal()
}

// Dialog is a native modal <dialog>: focus trapping, Escape and the
// backdrop come with the browser. It is shown as its header mounts
// (showAt) and closed by the effect below.
// wide: 620 px; 'full': as wide as the screen allows, styled by the screen
// that asks for it (its own stylesheet's .dialog-full).
// On a phone every dialog is a sheet from the bottom (ui/sheet.css,
// loaded off the first page: sheetStyles; docs/design-system.md,
// "Dialogs and sheets").
// page: on a phone, a full-screen page (an editor, as Outlook's and Google
// Calendar's): a bar that stays on top with Close ('close') or Back
// ('back', for a page that only shows), the title and `action` (Save),
// the content 16 px in from the edges. On a computer it is the ordinary
// dialog and `action` is not shown: the content keeps its buttons at the
// foot. Its styles are in ui/sheet.css, which a screen that asks for it imports.
// guard: asked before closing by Close, Escape or the back gesture: true
// closes at once; a promise (a question to the person) closes on yes and
// keeps the dialog otherwise (an editor with changes asks first).
// desktopBack also routes a computer's browser Back through the guard.
export function Dialog({ open, title, onClose, children, wide, page, action, guard, desktopBack }: {
  open: boolean; title: string; onClose: () => void; children: ReactNode; wide?: boolean | 'full'
  page?: 'close' | 'back'; action?: ReactNode; guard?: () => true | Promise<boolean>; desktopBack?: boolean
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const titleId = useId()
  // tryClose closes now and says true, or says false while the guard asks
  // (back then keeps the dialog's place in the history).
  const tryClose = (): boolean => {
    const ok = guard?.() ?? true
    if (ok === true) {
      onClose()
      return true
    }
    void ok.then((yes) => { if (yes) onClose() })
    return false
  }
  useBackCloses(open, tryClose, desktopBack)
  useEffect(() => {
    const d = ref.current
    if (!d) return
    if (open) sheetStyles()
    if (!open && d.open) d.close()
  }, [open])
  return (
    // Only this dialog's own close and cancel: React passes a nested
    // dialog's events up to its parents, which must stay open. Escape is
    // held back from the browser so that the guard decides.
    // A close event is acted on only while the dialog is still closed: the
    // browser sends it a task after close(), so a dialog shown again at
    // once (the Discard question asked again right after Cancel) got the
    // old closing's event and was answered "no" before anyone saw it.
    <dialog ref={ref} className={`dialog${wide === 'full' ? ' dialog-wide dialog-full' : wide ? ' dialog-wide' : ''}${page ? ' dialog-page' : ''}`} data-surface="dialog" onClose={(e) => { if (e.target === e.currentTarget && !e.currentTarget.open) onClose() }}
      onCancel={(e) => { if (e.target === e.currentTarget) { e.preventDefault(); tryClose() } }} aria-labelledby={titleId}>
      {open && (
        <>
          <header ref={showAt} className={`dialog-head${page === 'back' ? ' dialog-head-back' : ''}`}>
            {page === 'back' && <span className="dialog-back"><IconButton icon="back" label="Back" onClick={() => tryClose()} /></span>}
            <h2 id={titleId}>{title}</h2>
            {page && action && <span className="dialog-action">{action}</span>}
            <IconButton icon="x" label="Close" onClick={() => tryClose()} />
          </header>
          <div className="dialog-body">{children}</div>
        </>
      )}
    </dialog>
  )
}

// PhoneNote stands where editing is limited on a phone (the PDF
// workspace's edit tools, Office's editor): two words, shown only on a
// touch phone (styles.css), never blocking anything and never on a screen
// that only shows (docs/design.md, "Phone").
export function PhoneNote() {
  return <span className="phone-note">Best on a computer</span>
}

// Page is a screen's frame: its title and an optional action.
export function Page({ title, action, children, back }: { title: string; action?: ReactNode; children: ReactNode; back?: ReactNode }) {
  useEffect(() => {
    document.title = `${title} - Hearth Suite`
  }, [title])
  return (
    <div className="app-page">
      <div className="page-head">
        <NavToggle />
        {back}
        <h1>{title}</h1>
        {action && <div className="page-action">{action}</div>}
      </div>
      {children}
    </div>
  )
}

export function Empty({ icon, text, children }: { icon: IconName; text: string; children?: ReactNode }) {
  return (
    <div className="empty">
      <Icon name={icon} size={32} />
      <p>{text}</p>
      {children}
    </div>
  )
}

export function Badge({ children, tone = 'neutral' }: { children: ReactNode; tone?: 'neutral' | 'accent' | 'warn' | 'ok' }) {
  return <span className={`badge badge-${tone}`}>{children}</span>
}

export function Avatar({ name, size = 32 }: { name: string; size?: number }) {
  const hue = [...name].reduce((h, c) => (h * 31 + c.charCodeAt(0)) % 360, 7)
  return (
    <span className="avatar" style={{ width: size, height: size, fontSize: size * 0.4, background: `hsl(${hue} 45% 42%)` }} aria-hidden>
      {initialsOf(name)}
    </span>
  )
}

function initialsOf(name: string) {
  const p = name.trim().split(/\s+/).filter(Boolean)
  return ((p[0]?.[0] ?? '?') + (p.length > 1 ? p[p.length - 1][0] : '')).toUpperCase()
}

// Copy shows a secret with a button that copies it.
export function Copy({ value, label }: { value: string; label: string }) {
  const [done, setDone] = useState(false)
  return (
    <div className="copy">
      <code aria-label={label}>{value}</code>
      <IconButton icon={done ? 'check' : 'copy'} label={done ? 'Copied' : 'Copy'} onClick={async () => {
        await navigator.clipboard?.writeText(value).catch(() => {})
        setDone(true)
        setTimeout(() => setDone(false), 1500)
      }} />
    </div>
  )
}

// Toasts: short notes after an action, gone by themselves. A toast with
// an action (Undo after a delete) stays longer and carries its button.
type ToastAction = { label: string; run: () => void }
type ToastItem = { id: number; text: string; action?: ToastAction }
let push: (text: string, action?: ToastAction) => void = () => {}
export function toast(text: string, action?: ToastAction) {
  push(text, action)
}

export function Toasts() {
  const [items, setItems] = useState<ToastItem[]>([])
  useEffect(() => {
    let n = 0
    push = (text, action) => {
      const id = ++n
      setItems((xs) => [...xs, { id, text, action }])
      setTimeout(() => setItems((xs) => xs.filter((x) => x.id !== id)), action ? 7000 : 3000)
    }
  }, [])
  return (
    <div className="toasts" role="status" aria-live="polite">
      {items.map((t) => (
        <div key={t.id} className={`toast${t.action ? ' with-action' : ''}`}>
          {t.text}
          {t.action && <button type="button" onClick={() => { t.action!.run(); setItems((xs) => xs.filter((x) => x.id !== t.id)) }}>{t.action.label}</button>}
        </div>
      ))}
    </div>
  )
}

// Spinner for a screen still loading its data: a status, so its name is
// read out (an aria-label on a plain div is not allowed, and was silent).
export function Loading() {
  return <div className="loading" role="status" aria-label="Loading"><span /></div>
}

// ask opens a yes/no question in the app's own dialog (never the
// browser's) and resolves with the answer. <Asker /> draws it.
type Question = { text: string; action: string; danger: boolean; resolve: (yes: boolean) => void }
let showQuestion: (q: Question) => void = () => {}
export function ask(text: string, action: string, danger = true): Promise<boolean> {
  return new Promise((resolve) => showQuestion({ text, action, danger, resolve }))
}

export function Asker() {
  const [q, setQ] = useState<Question | null>(null)
  useEffect(() => {
    showQuestion = setQ
  }, [])
  const answer = (yes: boolean) => {
    q?.resolve(yes)
    setQ(null)
  }
  return (
    <Dialog open={q !== null} title={q?.action ?? ''} onClose={() => answer(false)}>
      <p>{q?.text}</p>
      <div className="actions">
        <Button onClick={() => answer(false)} autoFocus={q?.danger}>Cancel</Button>
        <Button kind={q?.danger ? 'danger' : 'primary'} onClick={() => answer(true)} autoFocus={!q?.danger}>{q?.action}</Button>
      </div>
    </Dialog>
  )
}

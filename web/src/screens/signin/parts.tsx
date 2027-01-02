// The pieces every sign-in design is drawn from: the mark and its lockup,
// the fields and buttons, and the first and second step as forms in the
// three ways the designs stage them. A design supplies only its frame
// (what stands around the form) and its stylesheet, so behaviour, names
// for screen readers and what password managers see are the same in all.
import { useEffect, useId, useRef, useState, type ButtonHTMLAttributes, type ComponentType, type FormEvent, type InputHTMLAttributes, type ReactNode, type Ref } from 'react'
import { lost, wordsOf } from '../../api/client'
import { returnPath } from '../../lib/signinReturn'
import { theming } from '../../lib/theming'
import { methodTitles, type GuestFlow, type KerberosFlow, type Method, type ResetFlow, type SecondFlow, type SigninLink, type SignInFlow } from './flow'
import './signin.css'

// ------------------------------------------------------------- mark --
// Hearth's mark: a flame with a second tongue and a warm heart, drawn on
// a 64 unit grid. The outline holds at 16px; the heart is the one warm
// colour on the page. The flame takes the instance's primary colour from
// the stylesheet (signin.css, .sx-mark stop).
const flame = 'M34 5C35 15 51 22 51 38C51 49.6 42.5 59 32 59C21.5 59 13 50.5 13 40C13 32 16.5 27 19 21C20.5 25 22.5 27.8 25.5 29C25 20 28 11.5 34 5Z'
const heart = 'M33 31.5C34 37.5 40.5 40.5 40.5 47C40.5 51.7 36.7 55 32 55C27.3 55 23.5 51.6 23.5 47C23.5 44 25 41.8 26.8 40C27.2 42.2 28.4 43.6 30 44C29.4 39.6 30.6 35 33 31.5Z'

function Mark() {
  const id = useId()
  return (
    <svg className="sx-mark" viewBox="0 0 64 64" aria-hidden="true">
      <defs>
        <linearGradient id={`${id}f`} x1="0" y1="0" x2="0" y2="1"><stop className="sx-mark-f0" offset="0" /><stop className="sx-mark-f1" offset="1" /></linearGradient>
        <linearGradient id={`${id}h`} x1="0" y1="0" x2="0" y2="1"><stop className="sx-mark-h0" offset="0" /><stop className="sx-mark-h1" offset="1" /></linearGradient>
      </defs>
      <path fill={`url(#${id}f)`} d={flame} /><path fill={`url(#${id}h)`} d={heart} />
    </svg>
  )
}

// Lockup is the brand as the page's head: the admins' logo when they set
// one (their own picture, never recoloured), else the mark and the
// instance's name set as a wordmark; the slogan under either when asked.
export function Lockup({ slogan = false }: { slogan?: boolean }) {
  const t = theming()
  return (
    <div className="sx-lockup">
      {t.logoUrl ? <img className="sx-logo" src={t.logoUrl} alt={t.name} /> : <span className="sx-lockup-row"><Mark /><span className="sx-wordmark">{t.name}</span></span>}
      {slogan && t.slogan && <p className="sx-slogan">{t.slogan}</p>}
    </div>
  )
}

// Legal is the imprint and privacy links, when the admins set them.
export function Legal({ className = '' }: { className?: string }) {
  const t = theming()
  if (!t.imprintUrl && !t.privacyUrl) return null
  return (
    <nav className={`sx-legal ${className}`} aria-label="Legal">
      {t.imprintUrl && <a href={t.imprintUrl} rel="noreferrer">Legal notice</a>}
      {t.privacyUrl && <a href={t.privacyUrl} rel="noreferrer">Privacy</a>}
    </nav>
  )
}

// ---------------------------------------------------------- controls --
// The glyphs these pages draw (Material Design Icons, Pictogrammers,
// Apache-2.0), as their paths. They are written out here and not
// imported from @mdi/js: that package is one module, so everything
// imported from it anywhere lands in the first page's icon chunk, and
// these belong to the signed-out pages alone.
const glyphs = {
  passkey: 'M11 10V12H9V14H7V12H5.8C5.4 13.2 4.3 14 3 14C1.3 14 0 12.7 0 11S1.3 8 3 8C4.3 8 5.4 8.8 5.8 10H11M3 10C2.4 10 2 10.4 2 11S2.4 12 3 12 4 11.6 4 11 3.6 10 3 10M16 14C18.7 14 24 15.3 24 18V20H8V18C8 15.3 13.3 14 16 14M16 12C13.8 12 12 10.2 12 8S13.8 4 16 4 20 5.8 20 8 18.2 12 16 12Z',
  alert: 'M11,15H13V17H11V15M11,7H13V13H11V7M12,2C6.47,2 2,6.5 2,12A10,10 0 0,0 12,22A10,10 0 0,0 22,12A10,10 0 0,0 12,2M12,20A8,8 0 0,1 4,12A8,8 0 0,1 12,4A8,8 0 0,1 20,12A8,8 0 0,1 12,20Z',
  back: 'M20,11V13H8L13.5,18.5L12.08,19.92L4.16,12L12.08,4.08L13.5,5.5L8,11H20Z',
  chevron: 'M8.59,16.58L13.17,12L8.59,7.41L10,6L16,12L10,18L8.59,16.58Z',
  eye: 'M12,9A3,3 0 0,1 15,12A3,3 0 0,1 12,15A3,3 0 0,1 9,12A3,3 0 0,1 12,9M12,4.5C17,4.5 21.27,7.61 23,12C21.27,16.39 17,19.5 12,19.5C7,19.5 2.73,16.39 1,12C2.73,7.61 7,4.5 12,4.5M3.18,12C4.83,15.36 8.24,17.5 12,17.5C15.76,17.5 19.17,15.36 20.82,12C19.17,8.64 15.76,6.5 12,6.5C8.24,6.5 4.83,8.64 3.18,12Z',
  // A desktop computer: signing in with the computer's own (Kerberos).
  computer: 'M21,16H3V4H21M21,2H3C1.89,2 1,2.89 1,4V16A2,2 0 0,0 3,18H10V20H8V22H16V20H14V18H21A2,2 0 0,0 23,16V4C23,2.89 22.1,2 21,2Z',
  // An office building: the organisation's own sign-in.
  org: 'M18,15H16V17H18M18,11H16V13H18M20,19H12V17H14V15H12V13H14V11H12V9H20M10,7H8V5H10M10,11H8V9H10M10,15H8V13H10M10,19H8V17H10M6,7H4V5H6M6,11H4V9H6M6,15H4V13H6M6,19H4V17H6M12,7V3H2V21H22V7H12Z',
  eyeOff: 'M2,5.27L3.28,4L20,20.72L18.73,22L15.65,18.92C14.5,19.3 13.28,19.5 12,19.5C7,19.5 2.73,16.39 1,12C1.69,10.24 2.79,8.69 4.19,7.46L2,5.27M12,9A3,3 0 0,1 15,12C15,12.35 14.94,12.69 14.83,13L11,9.17C11.31,9.06 11.65,9 12,9M12,4.5C17,4.5 21.27,7.61 23,12C22.18,14.08 20.79,15.88 19,17.19L17.58,15.76C18.94,14.82 20.06,13.54 20.82,12C19.17,8.64 15.76,6.5 12,6.5C10.91,6.5 9.84,6.68 8.84,7L7.3,5.47C8.74,4.85 10.33,4.5 12,4.5M3.18,12C4.83,15.36 8.24,17.5 12,17.5C12.69,17.5 13.37,17.43 14,17.29L11.72,15C10.29,14.85 9.15,13.71 9,12.28L5.6,8.87C4.61,9.72 3.78,10.78 3.18,12Z',
}
function Glyph({ d }: { d: string }) {
  return <svg className="sx-glyph" viewBox="0 0 24 24" aria-hidden="true"><path fill="currentColor" d={d} /></svg>
}

type BtnProps = ButtonHTMLAttributes<HTMLButtonElement> & { kind?: 'primary' | 'secondary' | 'quiet'; busy?: boolean; glyph?: string; trailing?: string }
// Btn: busy swaps the label for a spinner in the same box, so nothing
// moves; the button is disabled meanwhile and says so (aria-busy).
export function Btn({ kind = 'secondary', busy, glyph, trailing, children, className = '', disabled, type = 'button', ...rest }: BtnProps) {
  return (
    <button type={type} className={`sx-btn sx-btn-${kind} ${className}`} disabled={disabled || busy} aria-busy={busy || undefined} {...rest}>
      {glyph && <Glyph d={glyph} />}
      {children && <span className="sx-btn-label">{children}</span>}
      {trailing && <Glyph d={trailing} />}
    </button>
  )
}

type TextProps = InputHTMLAttributes<HTMLInputElement> & { label: string; inputRef?: Ref<HTMLInputElement>; after?: ReactNode }
// Text is a labelled field. `after` stands inside its right edge (the
// show-password button, the reveal staging's arrow).
export function Text({ label, inputRef, after, className = '', id, ...rest }: TextProps) {
  const auto = useId()
  const fid = id ?? auto
  return (
    <div className={`sx-field ${className}`}>
      <label htmlFor={fid}>{label}</label>
      <div className="sx-box">
        {/* placeholder " ": the stylesheet tells an empty field by it. */}
        <input id={fid} ref={inputRef} className="sx-input" placeholder=" " {...rest} />
        {after && <div className="sx-after">{after}</div>}
      </div>
    </div>
  )
}

// codeLength is the length of every typed one-time code: the
// authenticator's and the mailed ones alike.
export const codeLength = 6

// codeDigits is what a code field keeps of what arrived: the digits, at
// most six, so a pasted "123 456" or "123-456" fills all six places.
export function codeDigits(text: string): string {
  return text.replace(/\D/g, '').slice(0, codeLength)
}

type CodeProps = Omit<InputHTMLAttributes<HTMLInputElement>, 'value' | 'onChange' | 'type' | 'maxLength'> & { label: string; value: string; onValue: (code: string) => void }

// CodeBoxes is a six-digit code drawn as six places. One real field takes
// the keys, a paste, the keyboard's code suggestion and the system's
// autofill (one field is what iOS and Android fill from a text or an
// authenticator); its own text and caret are never painted. Each digit
// is drawn in its own place over it, with a caret drawn in the next
// empty one, so nothing depends on how a browser lays out or scrolls the
// field's text: on iPhone Safari a letter-spaced field scrolled sideways
// and drew the digits one place to the right (2026-12-09). The field
// carries no maxlength: the browser would cut a pasted "123 456" to
// "123 45" before codeDigits could drop the space.
export function CodeBoxes({ label, value, onValue, id, className = '', ...rest }: CodeProps) {
  const auto = useId()
  const fid = id ?? auto
  const field = useRef<HTMLInputElement>(null)
  // whole: every digit is selected (Select All, or a long press), so the
  // next key or paste replaces the code; the places show it.
  const [whole, setWhole] = useState(false)
  // The caret is always after the last digit: a tap on an earlier place
  // or a part selected would otherwise put it where no place shows it.
  // A selection of the whole code stays, as it is how a code is replaced.
  // Followed through the document's selectionchange and the field's
  // select event: React's onSelect misses a selection made by script.
  useEffect(() => {
    const el = field.current
    if (!el) return
    const follow = () => {
      if (document.activeElement !== el) return
      const n = el.value.length
      const all = n > 0 && el.selectionStart === 0 && el.selectionEnd === n
      setWhole(all)
      if (!all && (el.selectionStart !== n || el.selectionEnd !== n)) el.setSelectionRange(n, n)
    }
    document.addEventListener('selectionchange', follow)
    el.addEventListener('select', follow)
    el.addEventListener('focus', follow)
    return () => {
      document.removeEventListener('selectionchange', follow)
      el.removeEventListener('select', follow)
      el.removeEventListener('focus', follow)
    }
  }, [])
  return (
    <div className={`sx-field sx-code ${className}`}>
      <label htmlFor={fid}>{label}</label>
      <div className="sx-code-boxes" data-whole={(whole && value !== '') || undefined}>
        <input id={fid} className="sx-code-input" type="text" inputMode="numeric" autoComplete="one-time-code" autoCapitalize="none" autoCorrect="off" spellCheck={false}
          {...rest} ref={field} value={value} onChange={(e) => onValue(codeDigits(e.target.value))} />
        {Array.from({ length: codeLength }, (_, i) => (
          <span key={i} className="sx-code-cell" aria-hidden="true" data-caret={i === value.length || undefined}>{value[i] ?? ''}</span>
        ))}
      </div>
    </div>
  )
}

// Secret is the password field with its show and hide button: one input
// throughout, so password managers treat it as any other.
export function Secret({ after, ...rest }: Omit<TextProps, 'type'>) {
  const [shown, setShown] = useState(false)
  return (
    <Text {...rest} type={shown ? 'text' : 'password'} after={
      <>
        <button type="button" className="sx-icon-btn" aria-label={shown ? 'Hide password' : 'Show password'} aria-pressed={shown} onClick={() => setShown(!shown)}>
          <Glyph d={shown ? glyphs.eyeOff : glyphs.eye} />
        </button>
        {after}
      </>
    } />
  )
}

// Notice says what went wrong with the last attempt (a wrong password,
// too many attempts), read out at once.
export function Notice({ error }: { error: unknown }) {
  if (!error) return null
  return (
    <div className="sx-error" role="alert">
      <Glyph d={glyphs.alert} />
      <span>{wordsOf(error)}</span>
    </div>
  )
}

export function Or() {
  return <div className="sx-or" role="separator"><span>or</span></div>
}

// -------------------------------------------------------------- forms --
// What a design supplies: the page around the form. `aside` is the other
// ways in, which each frame places as it stages them.
export type FrameProps = { title: string; children: ReactNode; aside?: ReactNode }
export type Frame = ComponentType<FrameProps>

// What the page offers beside the password (Boot.ways): mail is set up,
// so a forgotten password can be reset; members may get a mailed code
// (codes: the admins left Emailed sign-in codes on); anyone may create
// an account.
export type Ways = { mail: boolean; codes: boolean; signup: boolean; kerberos?: boolean; kerberosSilent?: boolean }

const passwordProps = { label: 'Password', name: 'password', autoComplete: 'current-password', required: true } as const

// SignInForm is signing in, the same two pages in every design (Maintainer,
// 2026-12-06):
// - the name: username or email, Next, and on the same page the other
//   ways in (the organisation's provider, a passkey), Guest sign in and,
//   where the admins allow it, Create account;
// - the password, with the name shown as the way back, Get a code (a
//   code mailed to the account's address) and Forgot password.
// The name is typed once: the code, the reset and Guest sign in take it
// from here. A password manager that filled both fields on the first
// page (the password's sits there unseen) signs in from it.
//
// sso: the organisation's identity provider's name (docs/plans/
// organisations.md, O10a); notice: why its last round trip came back
// refused. beside: the design puts the other ways in on a row of its own
// beside the form (the card), not under the field. code: asking for the
// mailed code (its busy and error are the code flow's). kerberos: Kerberos
// sign-in, when the admins switched it on.
export function SignInForm({ flow, beside, Frame, sso, notice, ways, step, setStep, code, kerberos, onGuest, onForgot, onSignup }: {
  flow: SignInFlow; beside: boolean; Frame: Frame; sso?: string; notice?: unknown; ways: Ways; kerberos?: KerberosFlow
  step: 'id' | 'pw'; setStep: (s: 'id' | 'pw') => void
  code: { busy: boolean; error: unknown; ask: () => void }; onGuest: () => void; onForgot: () => void; onSignup: () => void
}) {
  const pw = useRef<HTMLInputElement>(null)
  // A refused password: the cursor goes back into the emptied field (on
  // the password's page; a password manager's try from the first page
  // lands there too).
  useEffect(() => { if (flow.failures) { setStep('pw'); pw.current?.focus() } }, [flow.failures]) // eslint-disable-line react-hooks/exhaustive-deps
  // Focus that the field's own autoFocus gives it as the form appears is
  // not the person's: it comes before the first effect has run. (Their
  // earlier press, signing out, would otherwise count as having touched
  // the field, and a browser that answers a passkey offer by itself
  // would sign straight back in.)
  const shown = useRef(false)
  useEffect(() => { shown.current = true }, [])

  // The username field. Passkeys are offered in its suggestions
  // (autocomplete "webauthn") from the moment the person touches it:
  // a press, a key, or focus they gave it themselves, never the autoFocus (flow.ts,
  // startOffer, says why not on load).
  const username = {
    label: 'Username or email', name: 'username', autoComplete: 'username webauthn', autoCapitalize: 'none', spellCheck: false, required: true,
    value: flow.login, onChange: (e: { target: { value: string } }) => flow.setLogin(e.target.value),
    onPointerDown: flow.startOffer, onKeyDown: flow.startOffer,
    onFocus: () => { if (shown.current && navigator.userActivation?.hasBeenActive) flow.startOffer() },
  } as const
  const password = { ...passwordProps, value: flow.password, onChange: (e: { target: { value: string } }) => flow.setPassword(e.target.value), inputRef: pw, 'aria-invalid': flow.error && flow.failures ? true : undefined } as const
  // The other ways in, as a list: the organisation's provider, Kerberos,
  // then the passkey. The provider's button is a top-level navigation to
  // Hearth's start (internal/sso), which sends the browser on to the
  // provider; Kerberos's is one request (flow.ts, useKerberos).
  const hasWays = flow.passkeys || !!sso || !!kerberos
  const others = (props: BtnProps = {}) => hasWays && (
    <div className="sx-ways-in">
      {sso && <Btn kind="secondary" glyph={glyphs.org} onClick={() => location.assign(ssoStart())} {...props}>{`Sign in with ${sso}`}</Btn>}
      {kerberos && <Btn kind="secondary" glyph={glyphs.computer} busy={kerberos.busy} onClick={() => { flow.clearError(); kerberos.run() }} {...props}>Sign in with Kerberos</Btn>}
      {flow.passkeys && <Btn kind="secondary" glyph={glyphs.passkey} busy={flow.prompting} onClick={flow.withPasskey} {...props}>Sign in with a passkey</Btn>}
    </div>
  )
  // Next: a password manager may have filled both fields already, and
  // then there is nothing more to ask.
  const next = (e: FormEvent) => {
    e.preventDefault()
    if (flow.password) return void flow.submit()
    flow.clearError()
    setStep('pw')
  }

  if (step === 'id') {
    return (
      <Frame title="Sign in" aside={beside ? others({ trailing: glyphs.chevron, className: 'sx-row-btn' }) : undefined}>
        <form className="sx-form" onSubmit={next}>
          <Notice error={notice} />
          <Text {...username} autoFocus />
          <input className="sx-offstage" type="password" name="password" autoComplete="current-password" tabIndex={-1} aria-hidden="true" value={flow.password} onChange={(e) => flow.setPassword(e.target.value)} />
          <Notice error={flow.error ?? kerberos?.error} />
          <div className="sx-actions"><Btn kind="primary" type="submit" busy={flow.sending}>Next</Btn></div>
          {!beside && hasWays && <><Or />{others()}</>}
          {(ways.mail || ways.signup) && (
            <div className="sx-links">
              {ways.mail && <Btn kind="quiet" disabled={flow.sending} onClick={() => { flow.clearError(); onGuest() }}>Guest sign in</Btn>}
              {ways.signup && <Btn kind="quiet" disabled={flow.sending} onClick={() => { flow.clearError(); onSignup() }}>Create account</Btn>}
            </div>
          )}
        </form>
      </Frame>
    )
  }
  return (
    <Frame title="Enter password">
      <form className="sx-form" onSubmit={flow.submit}>
        <button type="button" className="sx-identity" aria-label={`${flow.login}, change`} disabled={flow.sending} onClick={() => { flow.clearError(); flow.setPassword(''); setStep('id') }}>
          <Glyph d={glyphs.back} /><span>{flow.login}</span>
        </button>
        {/* The username stays in the form for password managers. */}
        <input className="sx-offstage" type="text" name="username" autoComplete="username" tabIndex={-1} aria-hidden="true" readOnly value={flow.login} />
        <Secret {...password} autoFocus />
        <Notice error={flow.error ?? code.error} />
        <div className="sx-actions"><Btn kind="primary" type="submit" busy={flow.sending}>Sign in</Btn></div>
        {ways.mail && (
          <div className="sx-links">
            {ways.codes && <Btn kind="quiet" busy={code.busy} disabled={flow.sending} onClick={() => { flow.clearError(); code.ask() }}>Get a code</Btn>}
            <Btn kind="quiet" disabled={flow.sending || code.busy} onClick={() => { flow.clearError(); onForgot() }}>Forgot password</Btn>
          </div>
        )}
      </form>
    </Frame>
  )
}

// ssoStart is the provider's round trip, coming back to where the page is
// (a path of this site; the server checks it again; lib/signinReturn.ts
// keeps one too long to carry).
function ssoStart(): string {
  const back = returnPath()
  return '/api/v1/auth/sso/start' + (back !== '/' ? `?next=${encodeURIComponent(back)}` : '')
}

const switchTo: Record<Method, string> = { totp: 'Use the authenticator app', passkey: 'Use a passkey', backup_code: 'Use a backup code', email_code: 'Email me a code' }

// SecondForm is the second step in a design's frame: the method the
// account prefers, the others one press away, and the way back.
export function SecondForm({ flow, Frame }: { flow: SecondFlow; Frame: Frame }) {
  const totp = flow.method === 'totp' || flow.method === 'email_code'
  return (
    <Frame title={methodTitles[flow.method]}>
      {flow.method === 'email_code' && !flow.sent ? (
        <div className="sx-form">
          <Btn kind="primary" busy={flow.busy} onClick={() => void flow.sendCode()} autoFocus>Send code</Btn>
          <Notice error={flow.error} />
        </div>
      ) : flow.method === 'passkey' ? (
        <div className="sx-form">
          <Btn kind="primary" glyph={glyphs.passkey} busy={flow.busy} onClick={flow.withPasskey} autoFocus>Use passkey</Btn>
          <Notice error={flow.error} />
        </div>
      ) : (
        <form className="sx-form" onSubmit={flow.submit}>
          {/* key: a fresh field (and its focus) for each method. */}
          {totp ? (
            <CodeBoxes key={flow.method} label="Code" name="code" required autoFocus aria-invalid={flow.error ? true : undefined}
              value={flow.code} onValue={flow.setCode} />
          ) : (
            <Text key={flow.method} label="Code" name="code" required autoFocus autoComplete="one-time-code" autoCapitalize="none" spellCheck={false} maxLength={32}
              aria-invalid={flow.error ? true : undefined} value={flow.code} onChange={(e) => flow.setCode(e.target.value)} />
          )}
          <Notice error={flow.error} />
          <div className="sx-actions"><Btn kind="primary" type="submit" busy={flow.busy}>Verify</Btn></div>
          {flow.method === 'email_code' && <Btn kind="quiet" disabled={flow.busy} onClick={() => void flow.sendCode()}>Send again</Btn>}
        </form>
      )}
      <div className="sx-ways">
        {flow.available.filter((m) => m !== flow.method).map((m) => <Btn key={m} kind="quiet" disabled={flow.busy} onClick={() => flow.setMethod(m)}>{switchTo[m]}</Btn>)}
        <Btn kind="quiet" disabled={flow.busy} onClick={flow.cancel}>Cancel</Btn>
      </div>
    </Frame>
  )
}

// GuestForm is Guest sign in: the guest's address (the name typed on
// the sign-in page, when one was) and Send code. Named as the guests'
// page; it answers the same for every address, and a member's is mailed
// its code as from Get a code.
export function GuestForm({ flow, login, setLogin, Frame, onBack }: { flow: GuestFlow; login: string; setLogin: (v: string) => void; Frame: Frame; onBack: () => void }) {
  return (
    <Frame title="Guest sign in">
      <form className="sx-form" onSubmit={flow.send}>
        <Text label="Email" name="email" type="email" autoComplete="email" autoCapitalize="none" spellCheck={false} required autoFocus
          value={login} onChange={(e) => setLogin(e.target.value)} />
        <Notice error={flow.error} />
        <div className="sx-actions"><Btn kind="primary" type="submit" busy={flow.busy}>Send code</Btn></div>
        <Btn kind="quiet" disabled={flow.busy} onClick={onBack}>Back</Btn>
      </form>
    </Frame>
  )
}

// CodeForm is the mailed code's page, for a guest and for a member's Get
// a code alike: the name as the way back, the code, and Send again after
// a wait.
export function CodeForm({ flow, Frame }: { flow: GuestFlow; Frame: Frame }) {
  return (
    <Frame title="Enter the code">
      <form className="sx-form" onSubmit={flow.verify}>
        <button type="button" className="sx-identity" aria-label={`${flow.addr}, change`} disabled={flow.busy} onClick={flow.change}>
          <Glyph d={glyphs.back} /><span>{flow.addr}</span>
        </button>
        <CodeBoxes label="Code" name="code" required autoFocus aria-invalid={flow.error ? true : undefined} value={flow.code} onValue={flow.setCode} />
        <Notice error={flow.error} />
        <div className="sx-actions"><Btn kind="primary" type="submit" busy={flow.busy}>Sign in</Btn></div>
        <Btn kind="quiet" disabled={flow.busy || flow.again > 0} onClick={() => void flow.send()}>{flow.again > 0 ? `Send again in ${flow.again} s` : 'Send again'}</Btn>
      </form>
    </Frame>
  )
}

// ForgotForm is Forgot password: the name typed on the sign-in page, and
// Send link. Sent says so for every name, with the name as the way back.
export function ForgotForm({ flow, login, setLogin, Frame, onBack }: { flow: ResetFlow; login: string; setLogin: (v: string) => void; Frame: Frame; onBack: () => void }) {
  if (flow.sent) return <Sent Frame={Frame} to={login} onBack={onBack} />
  return (
    <Frame title="Forgot password">
      <form className="sx-form" onSubmit={flow.send}>
        <Text label="Username or email" name="username" autoComplete="username" autoCapitalize="none" spellCheck={false} required autoFocus
          value={login} onChange={(e) => setLogin(e.target.value)} />
        <Notice error={flow.error} />
        <div className="sx-actions"><Btn kind="primary" type="submit" busy={flow.busy}>Send link</Btn></div>
        <Btn kind="quiet" disabled={flow.busy} onClick={onBack}>Back</Btn>
      </form>
    </Frame>
  )
}

// Sent is the page after a link was asked for: where it went, as the way
// back to signing in.
export function Sent({ Frame, to, onBack }: { Frame: Frame; to: string; onBack: () => void }) {
  return (
    <Frame title="Check your mail">
      <div className="sx-form">
        <button type="button" className="sx-identity" aria-label={`${to}, back to sign in`} onClick={onBack}>
          <Glyph d={glyphs.back} /><span>{to}</span>
        </button>
      </div>
    </Frame>
  )
}

// Again is the way on after a page's first request that reached no server:
// its link's token is out of the address by then, so a reload has none.
export function Again({ error, onClick }: { error: unknown; onClick: () => void }) {
  return lost(error) ? <div className="sx-actions"><Btn kind="primary" onClick={onClick}>Try again</Btn></div> : null
}

// LinkForm is a mailed sign-in link's step. This browser's own link
// signs in at once; any other says where the sign-in began, shows the
// code to type there, and offers to sign in here instead.
export function LinkForm({ link, flow, Frame }: { link: SigninLink; flow: GuestFlow; Frame: Frame }) {
  const started = useRef(false)
  useEffect(() => {
    if (link.mine && !started.current) {
      started.current = true
      void flow.verify(undefined, link)
    }
  }, [link, flow])
  if (link.mine) {
    return (
      <Frame title="Signing in">
        <div className="sx-form">
          <Notice error={flow.error} />
          {lost(flow.error) && <div className="sx-actions"><Btn kind="primary" busy={flow.busy} onClick={() => void flow.verify(undefined, link)}>Try again</Btn></div>}
        </div>
      </Frame>
    )
  }
  return (
    <Frame title={link.inApp ? 'Continue in the Hearth app' : 'Continue in the other browser'}>
      <div className="sx-form">
        <p className="sx-code-show" aria-label="Code">{link.code}</p>
        <Notice error={flow.error} />
        <div className="sx-actions"><Btn kind="primary" busy={flow.busy} onClick={() => void flow.verify(undefined, link)}>Sign in here</Btn></div>
      </div>
    </Frame>
  )
}

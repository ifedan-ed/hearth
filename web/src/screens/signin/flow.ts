// Signing in and the second step as state, without a look: every
// direction draws these the way it stages them, so the five cannot differ
// in behaviour. The requests are the ones screens/SignIn.tsx and
// TwoFactor.tsx make.
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api, ApiError, lost, type Boot } from '../../api/client'
import * as webauthn from '../../lib/webauthn'
import { keepForMail, returnFromMail } from '../../lib/signinReturn'
import { useUsable } from '../../lib/usable'
import * as passkey from './passkey'

// A prompt the person closed, one the page cancelled, or an autofill
// offer that could not be made is not an error.
const dismissed = (err: unknown) => err instanceof passkey.Unavailable || (err instanceof DOMException && (err.name === 'NotAllowedError' || err.name === 'AbortError'))
const asError = (err: unknown) => (err instanceof ApiError || lost(err) ? err : new ApiError(0, 'passkey', 'Passkey not accepted'))

// The server's prompt lasts five minutes (internal/auth, ceremonyTTL);
// the offer waiting in the username field is renewed before that, and
// only so many times: a page left open does not keep asking for ever.
const offerRenewMs = 4 * 60 * 1000
const offerRenewals = 3

export type SignInFlow = ReturnType<typeof useSignIn>

// useSignIn is the first step as state. The two ways in are independent:
// while a passkey prompt is open the password can still be typed and
// sent (a prompt that hangs must never be the only thing on the page),
// and whichever way succeeds first signs in and withdraws the other.
//
// offer: passkeys are also offered in the username field's suggestions.
// The server keeps a challenge for each such offer, so it is not asked
// for when the page loads (every visitor, signed in elsewhere or not,
// would cost one) but when the person first touches the field
// (startOffer, which the forms call from the field's own events).
//
// login: what the page opens with in the field (a guest's address from
// an invitation's link). The same name is the code's, the reset's and
// the sign-up's: typed once, it is carried to every step.
export function useSignIn(setBoot: (b: Boot) => void, opts: { offer?: boolean; login?: string } = {}) {
  const [login, setLogin] = useState(opts.login ?? '')
  const [password, setPassword] = useState('')
  const [sending, setSending] = useState(false)
  const [prompting, setPrompting] = useState(false)
  const [error, setError] = useState<unknown>(null)
  // failures counts refused passwords, so a form can put the cursor back
  // in the password field each time.
  const [failures, setFailures] = useState(0)
  // The offer waiting in the field, and the open prompt: each can be
  // withdrawn (the browser allows one at a time).
  const waiting = useRef<AbortController | null>(null)
  const prompt = useRef<AbortController | null>(null)
  const offer = useRef({ started: false, stopped: false, timer: 0, renewals: 0 })
  useUsable()

  // Leaving the page (signed in, or on to the second step) withdraws both.
  useEffect(() => () => {
    offer.current.stopped = true
    clearTimeout(offer.current.timer)
    waiting.current?.abort()
    prompt.current?.abort()
  }, [])

  const offerOnce = async () => {
    const o = offer.current
    if (o.stopped || !(await passkey.autofillAvailable()) || o.stopped) return
    const ctl = new AbortController()
    waiting.current = ctl
    o.timer = window.setTimeout(() => {
      ctl.abort()
      if (o.renewals++ < offerRenewals) void offerOnce()
      else o.started = false // the next touch of the field offers again
    }, offerRenewMs)
    try {
      setBoot(await passkey.signIn({ autofill: true, signal: ctl.signal }))
    } catch (err) {
      // Only the server refusing a passkey the person picked is worth
      // saying; a browser that would not wait is not.
      if (err instanceof ApiError && !o.stopped) setError(err)
    }
  }

  // startOffer: the person touched the username field.
  const startOffer = () => {
    const o = offer.current
    if (!opts.offer || o.started || o.stopped || prompting || !webauthn.supported()) return
    o.started = true
    o.renewals = 0
    void offerOnce()
  }

  const submit = async (e?: FormEvent) => {
    e?.preventDefault()
    setSending(true)
    setError(null)
    try {
      const boot = await api<Boot>('POST', '/auth/signin', { login, password })
      prompt.current?.abort()
      setBoot(boot)
    } catch (err) {
      setError(err)
      setPassword('')
      setFailures((n) => n + 1)
    } finally {
      setSending(false)
    }
  }

  const withPasskey = async () => {
    // The offer waiting in the field gives way to the prompt.
    clearTimeout(offer.current.timer)
    waiting.current?.abort()
    offer.current.started = false
    const ctl = new AbortController()
    prompt.current = ctl
    setPrompting(true)
    setError(null)
    try {
      setBoot(await passkey.signIn({ signal: ctl.signal }))
    } catch (err) {
      if (!dismissed(err)) setError(asError(err))
    } finally {
      setPrompting(false)
    }
  }

  return { login, setLogin, password, setPassword, sending, prompting, error, failures, clearError: () => setError(null), submit, withPasskey, startOffer, passkeys: webauthn.supported() }
}

// signedOutKey marks a tab whose person just signed out (Shell's
// signOut): the sign-in page then never tries Kerberos by itself, or the
// ticket would sign them straight back in.
export const signedOutKey = 'hearth.signed-out'
const signedOutHere = () => { try { return sessionStorage.getItem(signedOutKey) === '1' } catch { return false } }

// useKerberos is Kerberos sign-in (internal/kerbsignin): one request,
// which the browser answers with the computer's ticket when it has one
// for this site (HTTP Negotiate); the answer is a sign-in's, a second
// step included. silent: the admins chose to try it as the page opens,
// once per page and never right after a sign-out; a silent try that
// fails says nothing, the button's says why.
export function useKerberos(setBoot: (b: Boot) => void, silent: boolean) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const run = async (quiet = false) => {
    setBusy(true)
    setError(null)
    try {
      setBoot(await api<Boot>('POST', '/auth/kerberos'))
    } catch (err) {
      if (!quiet) setError(err)
    } finally {
      setBusy(false)
    }
  }
  useEffect(() => {
    if (!silent || silentTried || signedOutHere()) return
    silentTried = true
    void run(true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [silent])
  return { busy, error, run: () => void run(), clearError: () => setError(null) }
}
export type KerberosFlow = ReturnType<typeof useKerberos>
// silentTried: the page's one silent try was made (a sign-in page shown
// again after a cancelled second step does not try again).
let silentTried = false

export type Method = 'totp' | 'passkey' | 'backup_code' | 'email_code'
export const methodTitles: Record<Method, string> = { totp: 'Authenticator app', passkey: 'Passkey', backup_code: 'Backup code', email_code: 'Emailed code' }

// The second step's routes for a typed code, by method.
const codePath: Partial<Record<Method, string>> = { totp: '/auth/signin/totp', backup_code: '/auth/signin/backup-code', email_code: '/auth/signin/email-code' }
export type SecondFlow = ReturnType<typeof useSecondStep>

export function useSecondStep(methods: string[], setBoot: (b: Boot) => void) {
  const available = methods.filter((m): m is Method => m in methodTitles)
  const [method, setMethodState] = useState<Method>(available[0] ?? 'totp')
  const [code, setCode] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  // sent: an emailed code went out for this sign-in (the account chose
  // emailed codes under a two-factor policy).
  const [sent, setSent] = useState(false)
  useUsable()

  const cancel = async () => {
    await api('POST', '/auth/signout').catch(() => {})
    setBoot({ signedIn: false, apps: [], unread: 0, mailUnread: 0, confirmed: false, copilot: false })
  }

  const run = async (fn: () => Promise<Boot>) => {
    setBusy(true)
    setError(null)
    try {
      setBoot(await fn())
    } catch (err) {
      // The pending sign-in ran out: back to the first step.
      if (err instanceof ApiError && err.code === 'no_pending_signin') return cancel()
      if (!dismissed(err)) setError(asError(err))
      setCode('')
    } finally {
      setBusy(false)
    }
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    void run(() => api<Boot>('POST', codePath[method]!, { code }))
  }

  const sendCode = async () => {
    setBusy(true)
    setError(null)
    try {
      await api('POST', '/auth/signin/email-code/send')
      setSent(true)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }

  const withPasskey = () => run(async () => {
    const opts = await api<any>('POST', '/auth/signin/passkey/begin')
    const answer = await webauthn.get(opts)
    return api<Boot>('POST', '/auth/signin/passkey/finish', undefined, { raw: JSON.stringify(answer) })
  })

  const setMethod = (m: Method) => { setMethodState(m); setError(null); setCode('') }

  return { available, method, setMethod, code, setCode, busy, error, submit, withPasskey, cancel, sent, sendCode }
}

// The state the last code request answered, kept for this browser (not
// this tab: the mailed link opens in a new one), so a link carrying it is
// known as this browser's own (internal/auth guestcode.go).
const stateKey = 'hearth.signin-state'
function keepState(address: string, state: string) {
  try { localStorage.setItem(stateKey, JSON.stringify({ address, state })) } catch { /* private mode: the link then asks */ }
}
function heldState(address: string): string {
  try {
    const held = JSON.parse(localStorage.getItem(stateKey) ?? 'null') as { address?: string; state?: string } | null
    return held?.address === address ? held.state ?? '' : ''
  } catch { return '' }
}
function dropState() {
  try { localStorage.removeItem(stateKey) } catch { /* nothing kept */ }
}

// SigninLink is a mailed sign-in link opened here: /signin/code (begun
// in a browser) or /app/signin/code (begun in the app, opened here
// because the app is not on this device), with address, code and state
// in the fragment. mine: this browser asked for it.
export type SigninLink = { address: string; code: string; state: string; inApp: boolean; mine: boolean }

// readSigninLink reads such a link once and takes its secrets out of the
// address bar, so the code is not left in the history.
export function readSigninLink(): SigninLink | null {
  const inApp = location.pathname === '/app/signin/code'
  if (!inApp && location.pathname !== '/signin/code') return null
  const f = new URLSearchParams(location.hash.slice(1))
  history.replaceState(null, '', '/')
  const address = f.get('a') ?? '', code = f.get('c') ?? '', state = f.get('s') ?? ''
  if (!address || !/^\d{6}$/.test(code)) return null
  return { address, code, state, inApp, mine: !inApp && state !== '' && heldState(address) === state }
}

// useGuestCode is signing in with a mailed code: a guest's only way in
// (docs/plans/sharing-and-sites.md, section 3), from the Guest sign in
// page, and a member's Get a code beside the password. addr is the name
// typed on the sign-in page (useSignIn's login), never typed again.
// Asking says "sent" whoever the name is (the server answers the same);
// another code may be asked for after 30 seconds, as the server allows.
export function useGuestCode(setBoot: (b: Boot) => void, addr: string) {
  const [code, setCode] = useState('')
  const [sent, setSent] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [again, setAgain] = useState(0) // seconds until another code may be asked for
  useUsable()
  useEffect(() => {
    if (again <= 0) return
    const t = setTimeout(() => setAgain((n) => n - 1), 1000)
    return () => clearTimeout(t)
  }, [again])

  const send = async (e?: FormEvent) => {
    e?.preventDefault()
    setBusy(true)
    setError(null)
    try {
      const r = await api<{ state: string }>('POST', '/auth/signin/guest-code', { address: addr })
      keepState(addr.trim().toLowerCase(), r.state)
      keepForMail()
      setSent(true)
      setCode('')
      setAgain(30)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }

  // verify signs in with the code typed, or with a link's code (and its
  // state when the link is this browser's own).
  const verify = async (e?: FormEvent, link?: SigninLink) => {
    e?.preventDefault()
    setBusy(true)
    setError(null)
    try {
      const body = link ? { address: link.address, code: link.code, ...(link.mine ? { state: link.state } : {}) } : { address: addr, code }
      const b = await api<Boot>('POST', '/auth/signin/guest-code/verify', body)
      dropState()
      if (link?.mine) returnFromMail()
      setBoot(b)
    } catch (err) {
      setError(err)
      setCode('')
    } finally {
      setBusy(false)
    }
  }

  const change = () => { setSent(false); setCode(''); setError(null) }

  // Typing a new code takes away "Wrong or expired code": it was about the
  // code just cleared. A wait ("Too many tries") stays, as it still holds.
  const typeCode = (v: string) => {
    setCode(v)
    if (v && error instanceof ApiError && error.code === 'wrong_code') setError(null)
  }

  return { addr, code, setCode: typeCode, sent, busy, error, again, send, verify, change, clearError: () => setError(null) }
}
export type GuestFlow = ReturnType<typeof useGuestCode>

// useReset is Forgot password: the name typed on the sign-in page, and a
// link mailed to its account's address. "Sent" is said for every name.
export function useReset(login: string) {
  const [sent, setSent] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const send = async (e?: FormEvent) => {
    e?.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await api('POST', '/auth/reset', { login })
      keepForMail()
      setSent(true)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return { sent, busy, error, send, again: () => { setSent(false); setError(null) } }
}
export type ResetFlow = ReturnType<typeof useReset>

// The token the browser that asked for an account keeps, so the mailed
// link confirms here without the password (internal/users signup.go).
const signupKey = 'hearth.signup'
export function keepSignup(browser: string) {
  try { localStorage.setItem(signupKey, browser) } catch { /* private mode: the link asks for the password */ }
}
export function heldSignup(): string {
  try { return localStorage.getItem(signupKey) ?? '' } catch { return '' }
}
export function dropSignup() {
  try { localStorage.removeItem(signupKey) } catch { /* nothing kept */ }
}

// readToken takes a mailed link's token from the fragment, once, and out
// of the address bar, so it is not left in the history.
export function readToken(): string {
  const t = location.hash.slice(1)
  history.replaceState(null, '', '/')
  return /^[A-Za-z0-9_-]{20,64}$/.test(t) ? t : ''
}

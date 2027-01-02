// The signed-out pages: signing in, its second step, and a public link's
// password and "not found" pages, each in the instance's sign-in design
// (Theming, "Sign-in design"). This folder is its own chunk: the app
// asks for it only when nobody is signed in (App.tsx), a public link
// needs one of its pages, or an admin previews a design, so a signed-in
// person's first page carries none of it.
import { useState, type ReactNode } from 'react'
import { ApiError, type Boot, type Schemas } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import { returnFromSwitch, returnFromTrip } from '../../lib/signinReturn'
import { theming, type Theming } from '../../lib/theming'
import { CardFrame } from './card'
import { readSigninLink, useGuestCode, useKerberos, useReset, useSecondStep, useSignIn } from './flow'
import { CodeForm, ForgotForm, GuestForm, LinkForm, SecondForm, SignInForm, type Frame, type Ways } from './parts'
import { ConfirmForm, ResetForm, SignupForm } from './account'
import { InviteForm } from './invite'
import { ServerForm } from './server'
import { LinkAccountForm } from './link'
import { PhotoFrame } from './photo'
import { SetupForm } from './setup'
import { SplitFrame } from './split'

export type Design = Theming['signinDesign']

// Each design: its frame, and where the other ways in stand on the first
// page: beside the form (the card's own row) or under the field.
const designs: Record<Design, { Frame: Frame; beside: boolean }> = {
  split: { Frame: SplitFrame, beside: false },
  card: { Frame: CardFrame, beside: true },
  photo: { Frame: PhotoFrame, beside: false },
}

// SignIn is signing in: the name, then the password (parts.tsx,
// SignInForm), with the pages one press away from them: Guest sign in
// and the mailed code, Forgot password, Create account. The name typed
// is one state for all of them. `design` is the instance's unless the
// admins' preview names another.
// A guest's invitation links here with ?guest=<their address>: the
// page opens on Guest sign in with it filled in.
// A mailed sign-in link (/signin/code, /app/signin/code) opens on its own
// step: signed in at once when this browser asked for it, otherwise told
// where the sign-in began, with the way to sign in here instead.
//
// The organisation's provider (Boot.sso) adds its button; a round trip
// it refused comes back as /?sso=<code>, said once above the form.
// Kerberos (Boot.ways.kerberos) adds its own, and is tried as the page
// opens when the admins chose so (flow.ts, useKerberos).
export function SignIn({ setBoot, design = theming().signinDesign, sso = pageSSO(), ways = pageWays() }: { setBoot: (b: Boot) => void; design?: Design; sso?: string; ways?: Ways }) {
  const { Frame, beside } = designs[design]
  const [link] = useState(readSigninLink)
  const [notice] = useState(() => readSSONotice() ?? readEnded())
  const invited = new URLSearchParams(location.search).get('guest') ?? link?.address ?? ''
  // /?signup opens Create account where it is on: the native apps'
  // sign-in links there.
  const [view, setView] = useState<'signin' | 'guest' | 'forgot' | 'signup'>(
    invited !== '' ? 'guest' : ways.signup && new URLSearchParams(location.search).has('signup') ? 'signup' : 'signin')
  const [step, setStep] = useState<'id' | 'pw'>('id')
  const flow = useSignIn(setBoot, { offer: view === 'signin', login: invited })
  const guest = useGuestCode(setBoot, flow.login)
  const reset = useReset(flow.login)
  const kerberos = useKerberos(setBoot, !!ways.kerberos && !!ways.kerberosSilent)
  const back = () => { guest.clearError(); reset.again(); setView('signin') }
  if (link) return <LinkForm link={link} flow={guest} Frame={Frame} />
  // The code's page, from Guest sign in or from Get a code; its way back
  // is the page it came from.
  if (guest.sent) return <CodeForm flow={guest} Frame={Frame} />
  if (view === 'guest') return <GuestForm flow={guest} login={flow.login} setLogin={flow.setLogin} Frame={Frame} onBack={back} />
  if (view === 'forgot') return <ForgotForm flow={reset} login={flow.login} setLogin={flow.setLogin} Frame={Frame} onBack={back} />
  if (view === 'signup') return <SignupForm Frame={Frame} email={flow.login} onBack={back} />
  return <SignInForm flow={flow} beside={beside} Frame={Frame} sso={sso} notice={notice} ways={ways} step={step} setStep={setStep}
    kerberos={ways.kerberos ? kerberos : undefined}
    code={{ busy: guest.busy, error: guest.error, ask: () => void guest.send() }}
    onGuest={() => setView('guest')} onForgot={() => setView('forgot')} onSignup={() => setView('signup')} />
}

// pageWays is what the signed-out page offers (Boot.ways), as the page
// first said it: a Boot made here after a cancelled second step or a
// sign-out carries none.
let seenWays: Ways | null = null
function pageWays(): Ways {
  const w = currentBoot()?.ways
  if (w) seenWays = { mail: w.mail, codes: w.codes, signup: w.signup, kerberos: !!w.kerberos, kerberosSilent: !!w.kerberosSilent }
  return seenWays ?? { mail: false, codes: false, signup: false }
}

// pageSSO is the organisation's provider by name, remembered as pageWays is.
let seenSSO: string | undefined
function pageSSO() {
  const b = currentBoot()
  if (b?.ways || b?.sso) seenSSO = b.sso?.name
  return seenSSO
}

// The words for a refused round trip through the provider
// (internal/sso, the Code* refusals).
const ssoNotices: Record<string, string> = {
  expired: 'That sign-in took too long. Try again.',
  cancelled: 'Sign-in was cancelled',
  failed: 'Your organisation could not sign you in',
  unavailable: "Your organisation's sign-in is not available right now",
  no_account: 'There is no account for this sign-in',
  account_disabled: 'This account is disabled',
  other_account: 'This address belongs to another account',
  off: 'Sign-in through your organisation is not set up',
  too_many: 'Too many tries. Try again later.',
  sso_required: 'Sign in through your organisation',
}

// readSSONotice takes ?sso=<code> from the address, once, and puts back
// the address the sign-in was for (lib/signinReturn.ts).
function readSSONotice(): ApiError | null {
  const code = new URLSearchParams(location.search).get('sso')
  if (!code) {
    returnFromSwitch()
    return null
  }
  returnFromTrip()
  return new ApiError(400, code, ssoNotices[code] ?? ssoNotices.failed)
}

// readEnded: this tab's session ended by itself (Shell.tsx, ended); said once.
function readEnded(): ApiError | null {
  try {
    if (!sessionStorage.getItem('hearth.ended')) return null
    sessionStorage.removeItem('hearth.ended')
    return new ApiError(401, 'signed_out', 'You were signed out')
  } catch { return null }
}

// SSOLinkPage links an existing account to the organisation's provider
// with its password, once (/signin/sso/link#<ticket>).
export function SSOLinkPage({ setBoot }: { setBoot: (b: Boot) => void }) {
  return <LinkAccountForm Frame={designs[theming().signinDesign].Frame} setBoot={setBoot} />
}

// SecondStep is the second step of a pending sign-in.
export function SecondStep({ methods, setBoot }: { methods: string[]; setBoot: (b: Boot) => void }) {
  return <SecondForm flow={useSecondStep(methods, setBoot)} Frame={designs[theming().signinDesign].Frame} />
}

// TwoFactorSetup is the setup step of a sign-in a two-factor policy
// holds (docs/plans/organisations.md, O2).
export function TwoFactorSetup({ info, setBoot }: { info: Schemas['SetupInfo']; setBoot: (b: Boot) => void }) {
  return <SetupForm info={info} Frame={designs[theming().signinDesign].Frame} setBoot={setBoot} />
}

// Where the page was opened, read as this chunk loads: before any of
// its pages takes a link's token (and with it the path) out of the
// address bar.
const openedAt = location.pathname

// Invitation is the page of a mailed link that makes or opens an account
// whether or not someone is signed in here (App.tsx): an invitation's
// (/invite#<token>), a reset link's (/invite/reset#<token>), or the link that
// confirms a new account's address (/invite/confirm#<token>). So is the
// link that invites somebody of another server (/invite/server?token=).
export function Invitation({ setBoot }: { setBoot: (b: Boot) => void }) {
  const Frame = designs[theming().signinDesign].Frame
  if (openedAt === '/invite/reset') return <ResetForm Frame={Frame} setBoot={setBoot} />
  if (openedAt === '/invite/confirm') return <ConfirmForm Frame={Frame} setBoot={setBoot} />
  if (openedAt === '/invite/server') return <ServerForm Frame={Frame} />
  return <InviteForm Frame={Frame} setBoot={setBoot} />
}

// SignedOutPage is any other signed-out page in the same frame (a public
// link's password, a link that is gone): a title and what stands under it.
export function SignedOutPage({ title, children }: { title: string; children?: ReactNode }) {
  const { Frame } = designs[theming().signinDesign]
  return <Frame title={title}>{children}</Frame>
}

export { Btn, Notice, Secret } from './parts'

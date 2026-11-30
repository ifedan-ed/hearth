// The signed-out pages: signing in, its second step, and a public link's
// password and "not found" pages, each in the instance's sign-in design
// (Theming, "Sign-in design"). This folder is its own chunk: the app
// asks for it only when nobody is signed in (App.tsx), a public link
// needs one of its pages, or an admin previews a design, so a signed-in
// person's first page carries none of it.
import { useState, type ReactNode } from 'react'
import { ApiError, type Boot, type Schemas } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import { theming, type Theming } from '../../lib/theming'
import { CardFrame } from './card'
import { readSigninLink, useGuestCode, useSecondStep, useSignIn } from './flow'
import { GuestForm, LinkForm, SecondForm, SignInForm, type Frame, type Staging } from './parts'
import { InviteForm } from './invite'
import { LinkAccountForm } from './link'
import { PhotoFrame } from './photo'
import { SetupForm } from './setup'
import { SplitFrame } from './split'

export type Design = Theming['signinDesign']

// Each design: its frame, and how it stages the first step.
const designs: Record<Design, { Frame: Frame; staging: Staging }> = {
  split: { Frame: SplitFrame, staging: 'together' },
  card: { Frame: CardFrame, staging: 'identifier' },
  photo: { Frame: PhotoFrame, staging: 'passkey' },
}

// SignIn is the first step. `design` is the instance's unless the
// admins' preview names another.
// A guest's invitation links here with ?guest=<their address>: the
// page opens on the code form with it filled in.
// A mailed sign-in link (/signin/code, /app/signin/code) opens on its own
// step: signed in at once when this browser asked for it, otherwise told
// where the sign-in began, with the way to sign in here instead.
//
// The organisation's provider (Boot.sso) adds its button; a round trip
// it refused comes back as /?sso=<code>, said once above the form.
export function SignIn({ setBoot, design = theming().signinDesign, sso = currentBoot()?.sso?.name }: { setBoot: (b: Boot) => void; design?: Design; sso?: string }) {
  const { Frame, staging } = designs[design]
  const [link] = useState(readSigninLink)
  const [notice] = useState(readSSONotice)
  const invited = new URLSearchParams(location.search).get('guest') ?? link?.address ?? ''
  const [byCode, setByCode] = useState(invited !== '')
  const flow = useSignIn(setBoot, { offer: !byCode })
  const guest = useGuestCode(setBoot, invited)
  if (link) return <LinkForm link={link} flow={guest} Frame={Frame} />
  if (byCode) return <GuestForm flow={guest} Frame={Frame} onBack={() => setByCode(false)} />
  return <SignInForm flow={flow} staging={staging} Frame={Frame} onCode={() => setByCode(true)} sso={sso} notice={notice} />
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

// readSSONotice takes ?sso=<code> from the address, once.
function readSSONotice(): ApiError | null {
  const code = new URLSearchParams(location.search).get('sso')
  if (!code) return null
  history.replaceState(null, '', location.pathname)
  return new ApiError(400, code, ssoNotices[code] ?? ssoNotices.failed)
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

// Invitation is an invitation's page (/invite#<token>).
export function Invitation({ setBoot }: { setBoot: (b: Boot) => void }) {
  return <InviteForm Frame={designs[theming().signinDesign].Frame} setBoot={setBoot} />
}

// SignedOutPage is any other signed-out page in the same frame (a public
// link's password, a link that is gone): a title and what stands under it.
export function SignedOutPage({ title, children }: { title: string; children?: ReactNode }) {
  const { Frame } = designs[theming().signinDesign]
  return <Frame title={title}>{children}</Frame>
}

export { Btn, Notice, Secret } from './parts'

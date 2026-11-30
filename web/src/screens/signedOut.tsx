// The door to the signed-out pages (screens/signin), which are their own
// chunk: a signed-in person's first page carries none of their code,
// styles, pictures or fonts. The chunk is asked for as soon as the page
// knows nobody is signed in (main.tsx calls startSignedOut before React
// draws anything), so it travels beside the app's own code, not after it.
import { useEffect, useState } from 'react'
import type { Boot, Schemas } from '../api/client'
import { forgetDeviceKeys } from '../lib/devicekeys'

const load = () => import('./signin')
type Pages = Awaited<ReturnType<typeof load>>
let started: Promise<Pages> | null = null

export function startSignedOut(): Promise<Pages> {
  // Nobody is signed in in this browser: whatever keys a session kept here
  // go (lib/devicekeys).
  if (!started) forgetDeviceKeys()
  return (started ??= load())
}

// SignedOut draws the first step, or the second when a sign-in is
// pending, once the chunk is there. It does not suspend: React holds
// content behind a Suspense fallback back for 300 ms (shell/modules.ts,
// lazyScreen), which a sign-in page cannot afford.
// invite: the page is an invitation's link (/invite), which opens its
// own step whether or not someone is signed in here.
// setup: a sign-in held at a two-factor policy's setup step.
// ssoLink: linking an account to the organisation's provider
// (/signin/sso/link).
export function SignedOut({ pending, setup, setBoot, invite, ssoLink }: { pending?: string[] | null; setup?: Schemas['SetupInfo'] | null; setBoot: (b: Boot) => void; invite?: boolean; ssoLink?: boolean }) {
  const [pages, setPages] = useState<Pages | null>(null)
  useEffect(() => {
    let live = true
    void startSignedOut().then((p) => live && setPages(p))
    return () => { live = false }
  }, [])
  if (!pages) return null
  if (setup) return <pages.TwoFactorSetup info={setup} setBoot={setBoot} />
  if (invite) return <pages.Invitation setBoot={setBoot} />
  if (ssoLink) return <pages.SSOLinkPage setBoot={setBoot} />
  return pending?.length ? <pages.SecondStep methods={pending} setBoot={setBoot} /> : <pages.SignIn setBoot={setBoot} />
}

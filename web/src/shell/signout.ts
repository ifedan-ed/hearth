// Leaving an account: Sign out (the account card, the idle limit), and
// Switch account on a page the account cannot open (NoAccess.tsx). Loaded
// with that page's code, when one of them is pressed: few visits are.
import { api, ApiError } from '../api/client'
import { forgetDeviceKeys } from '../lib/devicekeys'
import { connect, disconnect } from '../lib/events'
import { keepForSwitch } from '../lib/signinReturn'
import { toast } from '../ui/ui'

// next: on to the organisation's provider's own sign-out, when the admins
// chose that (internal/sso).
type Out = { next?: string } | null | undefined

function forget() {
  disconnect()
  forgetDeviceKeys()
  // The sign-in page must not sign this tab straight back in with the
  // computer's Kerberos ticket (screens/signin/flow.ts, signedOutKey; the
  // name is written out so this does not load that chunk).
  try { sessionStorage.setItem('hearth.signed-out', '1') } catch { /* no storage: the page then may try */ }
}

/** Sign out, to the start page's sign-in. Where the server was not reached
 *  the person is still signed in, and is told; after the idle limit the
 *  page is left all the same (the server ends an unused session itself). */
export async function signOut(idle?: boolean) {
  disconnect() // it would hear of the session's end and say so
  let out: Out
  try {
    out = await api<Out>('POST', '/auth/signout')
  } catch (e) {
    // true alone: a button gives its press.
    if (idle !== true && !(e instanceof ApiError && e.status === 401)) {
      connect()
      toast('Not signed out. Try again')
      return
    }
  }
  forget()
  location.assign(out?.next || '/')
}

/** Sign out and show the sign-in page at this address, so whoever signs in
 *  next opens it. The event stream goes first: it would hear of the
 *  session's end and leave for the start page. */
export async function switchAccount() {
  disconnect()
  let out: Out
  try {
    out = await api<Out>('POST', '/auth/signout')
  } catch (e) {
    connect()
    throw e
  }
  forget()
  keepForSwitch()
  if (out?.next) location.assign(out.next)
  else location.reload()
}

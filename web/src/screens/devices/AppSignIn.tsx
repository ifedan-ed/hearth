// "Sign in to an app" (/connect/app/<request>): where a native app sends
// the person's browser when it cannot ask for their passkey itself
// (internal/auth/appsignin.go). The shell has signed them in by then, in
// whatever way this server has; the page says which app asks, on which
// device, for which server and as whom, and Allow sends the browser back
// to the app.
//
// As on "Connect a device", nothing in the address allows by itself and no
// button has the focus when the page opens. What a new sign-in would be
// refused for, Allow is refused for with the reason (a policy, a second step
// set up since), and the request waits. Allow asks for the password
// again when the browser signed in long ago (the API's confirm_required
// opens the shell's prompt); one that just signed in is not asked twice.
import { useState } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { when } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import type { Boot } from '../../api/client'
import { Icon } from '../../ui/icons'
import { Button, ErrorText, Loading, useAction } from '../../ui/ui'
import { iso, systemIcon, systemName } from './devices'

export function AppSignIn({ request, boot }: { request: string; boot: Boot }) {
  const address = `/security/app-signins/${encodeURIComponent(request)}`
  const { data, error } = useData(() => api<Schemas['AppSigninView']>('GET', address), [request])
  // The app's address, once decided. The browser is sent there at once; the
  // link stays for one that asks for a press of its own first.
  const [back, setBack] = useState<{ url: string; allowed: boolean } | null>(null)
  const [gone, setGone] = useState(false)
  const decide = async (what: 'allow' | 'cancel') => {
    try {
      const { url } = await api<Schemas['AppSigninDecidedOutputBody']>('POST', `${address}/${what}`)
      setBack({ url, allowed: what === 'allow' })
      location.assign(url)
    } catch (e) {
      if (!(e instanceof ApiError) || e.status !== 404) throw e
      setGone(true)
    }
  }
  const allow = useAction(() => decide('allow'))
  const cancel = useAction(() => decide('cancel'))
  // Another person's browser session (a shared computer): signed out as
  // the header's Sign out does, then this same page asks who they are (the
  // signed-out page forgets the keys kept for them, lib/devicekeys).
  const other = useAction(async () => {
    await api('POST', '/auth/signout')
    try { sessionStorage.setItem('hearth.signed-out', '1') } catch { /* no storage */ }
    location.reload()
  })
  useUsable(data !== null || error !== null)
  // Refused for how this browser signed in: another sign-in puts it right.
  const again = allow.error instanceof ApiError && (allow.error.code === 'sign_in_again' || allow.error.code === 'sso_required')
  const busy = allow.busy || cancel.busy || other.busy
  const ended = gone || (error instanceof ApiError && error.status === 404)
  return (
    <div className="connect">
      <div className="connect-card">
        <h1>{data ? `Sign in to ${data.app}` : 'Sign in to an app'}</h1>
        {ended ? <p className="connect-note">This sign-in has ended. Start again in the app.</p>
          : error ? <p className="connect-note">Something went wrong</p>
            : !data ? <Loading /> : (
              <>
                <div className="connect-device">
                  <span className="connect-icon"><Icon name={systemIcon(data.platform)} size={28} /></span>
                  <span className="connect-text">
                    <span className="connect-name">{data.device}</span>
                    <span className="muted">{systemName(data.platform)} · {data.app}</span>
                  </span>
                </div>
                {back ? (
                  <div className="stack connect-form">
                    <p className="connect-note" role="status">{back.allowed ? 'Signed in' : 'Cancelled'}</p>
                    <div className="connect-actions"><a className="btn btn-primary" href={back.url}>Return to {data.app}</a></div>
                  </div>
                ) : (
                  <form className="stack connect-form" onSubmit={(e) => { e.preventDefault(); void allow.run() }}>
                    <dl className="connect-from">
                      <dt>Server</dt><dd>{data.server}</dd>
                      <dt>Account</dt><dd>{boot.user?.username}</dd>
                      {data.address !== '' && <><dt>From</dt><dd>{data.address}</dd></>}
                      <dt>Requested</dt><dd>{when(iso(data.started)!)}</dd>
                    </dl>
                    {!data.sameAddress && (
                      <p className="connect-caution" role="note">
                        <Icon name="info" size={18} />
                        <span>This request came from another network than this browser</span>
                      </p>
                    )}
                    <p className="connect-rule">Allow only if you started this in the app just now</p>
                    <ErrorText error={allow.error || cancel.error || other.error} />
                    <div className="connect-actions">
                      <Button type="button" onClick={() => void cancel.run()} busy={cancel.busy} disabled={busy}>Cancel</Button>
                      <Button type="submit" kind="primary" busy={allow.busy} disabled={busy}>Allow</Button>
                    </div>
                    <Button type="button" kind="ghost" onClick={() => void other.run()} busy={other.busy} disabled={busy}>{again ? 'Sign in again' : 'Use another account'}</Button>
                  </form>
                )}
              </>
            )}
      </div>
    </div>
  )
}

// "Connect a device" (/connect/<grant>, docs/sync-api.md 3.2): where a
// sync client sends the person's browser. They are signed in as always
// (the shell has done that, with their second factor) and see the device's
// name and system, where its request came from and when. A grant is one
// of two kinds:
//
//   browser  Allow or Cancel, nothing typed: the ordinary way, for a
//            device that opened this page itself.
//   code     the device has no browser, so it shows a short code and the
//            person types it here (the page never shows it). A wrong code
//            is said so; the fifth denies the request.
//
// Allow is one press that gives a device the person's files, so it is
// only ever the person's own press: nothing in the address allows by
// itself, and Allow is not focused when the page opens (a stray Enter
// must not allow). Connecting asks for the password again when the last
// confirmation is old (the API's confirm_required opens the shell's
// prompt).
import { useState } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { when } from '../../lib/format'
import { match } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import type { ScreenProps } from '../../shell/modules'
import { Icon } from '../../ui/icons'
import { Button, ErrorText, Field, Loading, useAction } from '../../ui/ui'
import { AppSignIn } from './AppSignIn'
import { iso, systemIcon, systemName } from './devices'
import './connect.css'

type Grant = Schemas['GrantView']

// What ended the request on this page, when it was not the grant's own
// state: decided here, refused after too many wrong codes, or gone (the
// device has collected its answer, so the server no longer keeps it).
type Done = 'connected' | 'cancelled' | 'refused' | 'gone'

// Refusals that mean the request is over or has changed: the page then
// shows the grant as it now is rather than an error under the buttons.
const ended = new Set(['grant_expired', 'grant_decided', 'grant_code', 'not_found'])

// An app signing in on this page (/connect/app/<request>) has its own card.
export default function Connect(props: ScreenProps) {
  const app = match('/connect/app/:request', props.path)?.request
  return app ? <AppSignIn request={app} boot={props.boot} /> : <ConnectDevice path={props.path} />
}

function ConnectDevice({ path }: { path: string }) {
  const grant = match('/connect/:grant', path)?.grant ?? ''
  const address = `/security/device-grants/${encodeURIComponent(grant)}`
  const { data, error } = useData(() => api<Grant>('GET', address), [grant])
  // now: the grant as last read after a refusal (it ran out, was decided
  // in another tab, or the fifth wrong code denied it).
  const [now, setNow] = useState<Grant | null>(null)
  const [done, setDone] = useState<Done | null>(null)
  const [code, setCode] = useState('')
  const byCode = data?.approval === 'code'
  // decide sends the person's answer; a refusal that ends the request
  // re-reads it, so the page says what happened.
  const decide = async (what: 'connect' | 'cancel', body: object | undefined, then: Done) => {
    try {
      await api('POST', `${address}/${what}`, body)
      setDone(then)
    } catch (e) {
      if (!(e instanceof ApiError) || !ended.has(e.code)) throw e
      let seen: Grant
      try {
        seen = await api<Grant>('GET', address)
      } catch (again) {
        if (!(again instanceof ApiError) || again.status !== 404) throw again
        setDone('gone')
        return
      }
      if (seen.state === 'pending') throw e
      setNow(seen)
      if (e.code === 'grant_code') setDone('refused')
    }
  }
  const connect = useAction(() => decide('connect', byCode ? { code } : {}, 'connected'))
  const cancel = useAction(() => decide('cancel', undefined, 'cancelled'))
  useUsable(data !== null || error !== null)
  const state = done ?? now?.state ?? data?.state
  return (
    <div className="connect">
      <div className="connect-card">
        <h1>Connect a device</h1>
        {error ? <p className="connect-note">{!(error instanceof ApiError) ? 'Something went wrong' : error.status === 404 ? 'This link is no longer valid'
          // Guests have no files of their own to sync.
          : error.status === 403 ? "Connecting a device isn't available to this account" : 'Something went wrong'}</p>
          : !data ? <Loading /> : (
            <>
              <div className="connect-device">
                <span className="connect-icon"><Icon name={systemIcon(data.platform)} size={28} /></span>
                <span className="connect-text">
                  <span className="connect-name">{data.name}</span>
                  <span className="muted">{systemName(data.platform)} · {data.client}</span>
                </span>
              </div>
              {state === 'pending' ? (
                <form className="stack connect-form" onSubmit={(e) => { e.preventDefault(); connect.run() }}>
                  <dl className="connect-from">
                    {data.address !== '' && <><dt>From</dt><dd>{data.address}</dd></>}
                    <dt>Requested</dt><dd>{when(iso(data.started)!)}</dd>
                  </dl>
                  {!data.sameAddress && (
                    <p className="connect-caution" role="note">
                      <Icon name="info" size={18} />
                      <span>This request came from another network than this browser</span>
                    </p>
                  )}
                  <p className="connect-rule">Allow only if you started this on your device just now</p>
                  {byCode && (
                    <Field label="Code on the device" className="connect-code" value={code} onChange={(e) => setCode(e.target.value)}
                      autoComplete="off" autoCapitalize="characters" spellCheck={false} maxLength={32} placeholder="ABCD-1234" required autoFocus />
                  )}
                  <ErrorText error={connect.error || cancel.error} />
                  <div className="connect-actions">
                    <Button type="button" onClick={() => cancel.run()} busy={cancel.busy} disabled={connect.busy}>Cancel</Button>
                    <Button type="submit" kind="primary" busy={connect.busy} disabled={cancel.busy || (byCode && code.trim() === '')}>
                      {byCode ? 'Connect' : 'Allow'}
                    </Button>
                  </div>
                </form>
              ) : <p className="connect-note connect-ended" role="status">{stateText(state)}</p>}
            </>
          )}
      </div>
    </div>
  )
}

function stateText(state: string | undefined): string {
  switch (state) {
    case 'connected': case 'approved': return 'Connected. You can close this page.'
    case 'cancelled': case 'denied': return 'Cancelled'
    case 'refused': return 'Too many wrong codes. Start again on the device.'
    case 'gone': return 'This link is no longer valid'
    default: return 'This request has expired. Start again on the device.'
  }
}

// Certificates: what one signs with. One's own certificate (a PKCS#12
// file; kept with one's Office settings, the one store of it), or one
// from Hearth's own authority, which is trusted only where its
// certificate is installed, as the screen says plainly.
import { useState } from 'react'
import { currentBoot } from '../../lib/boot'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { ask, Button, ErrorText, Field, Loading, Page, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { fileBase64, sapi, type Certs } from './sapi'

const day = (s: string) => new Date(s).toLocaleDateString(undefined, { day: 'numeric', month: 'long', year: 'numeric' })

function Cert({ c }: { c: NonNullable<Certs['own']> }) {
  return (
    <dl className="sign-cert">
      <dt>Name</dt><dd>{c.subject}</dd>
      <dt>Issued by</dt><dd>{c.issuer}</dd>
      <dt>Valid until</dt><dd>{day(c.notAfter)}</dd>
      <dt>Fingerprint</dt><dd className="mono small">{c.fingerprint}</dd>
    </dl>
  )
}

export default function Certificates() {
  const { data, error, reload, setData } = useData(() => sapi.certs())
  const [file, setFile] = useState<File | null>(null)
  const [password, setPassword] = useState('')
  useUsable(data !== null || error !== null)
  const act = useAction(async (what: 'issue' | 'revoke' | 'own' | 'remove-own') => {
    if (what === 'issue') setData(await sapi.issue())
    else if (what === 'revoke') {
      if (await ask('Revoke your Hearth certificate? Signatures made with it stay valid for the time they were made.', 'Revoke')) setData(await sapi.revoke())
    } else if (what === 'own') {
      setData(await sapi.own(await fileBase64(file!), password))
      setFile(null)
      setPassword('')
    } else if (await ask('Remove your own certificate from Hearth?', 'Remove')) setData(await sapi.own('', ''))
  })
  if (error) return <Page title="Certificates"><NotNow error={error} retry={reload} /></Page>
  if (!data) return <Loading />
  return (
    <Page title="Certificates">
      <div className="stack sign-certs">
        <section className="card stack">
          <h2>Your own certificate</h2>
          <p className="muted">A certificate from a certificate authority (a .p12 or .pfx file). Signatures made with it are trusted wherever that authority is. It is kept with your Office settings, so documents signed in Office use the same one.</p>
          {data.own ? <Cert c={data.own} /> : null}
          <div className="field-pair">
            <label className="field"><span>Certificate file</span>
              <input type="file" accept=".p12,.pfx,application/x-pkcs12" onChange={(e) => setFile(e.target.files?.[0] ?? null)} />
            </label>
            <Field label="Its password" type="password" autoComplete="off" value={password} onChange={(e) => setPassword(e.target.value)} />
          </div>
          <div className="row wrap">
            <Button kind="primary" disabled={!file} busy={act.busy} onClick={() => void act.run('own')}>{data.own ? 'Replace' : 'Add'}</Button>
            {data.own && <Button busy={act.busy} onClick={() => void act.run('remove-own')}>Remove</Button>}
          </div>
        </section>
        {/* Hearth's authority vouches for its members, not for guests. */}
        {currentBoot()?.user?.kind !== 'guest' && <section className="card stack">
          <h2>A certificate from Hearth</h2>
          <p className="muted">Hearth can issue you a certificate from its own authority. Its signatures are trusted only where Hearth's authority certificate is installed; elsewhere they show as intact but from an unknown signer.</p>
          {data.hearth ? <Cert c={data.hearth} /> : <p>You have none yet.</p>}
          <div className="row wrap">
            <Button kind={data.hearth ? 'secondary' : 'primary'} busy={act.busy} onClick={() => void act.run('issue')}>{data.hearth ? 'Renew' : 'Get a certificate'}</Button>
            {data.hearth && <Button busy={act.busy} onClick={() => void act.run('revoke')}>Revoke</Button>}
          </div>
        </section>}
        <section className="card stack">
          <h2>Hearth's authority</h2>
          <Cert c={data.authority} />
          <div className="row"><a className="btn btn-secondary" href={data.authorityUrl} download="hearth-signing-ca.crt">Download its certificate</a></div>
          <p className="muted">{data.timestamps
            ? 'Signatures get a timestamp from an independent authority and carry the data to verify them for years.'
            : 'Timestamps are not set up on this server: signatures carry only the signer\'s own clock.'}</p>
        </section>
        <ErrorText error={act.error} />
      </div>
    </Page>
  )
}

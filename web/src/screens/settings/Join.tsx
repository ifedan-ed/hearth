// Settings, Account for a guest who may get a full account (Boot's
// mayJoin; internal/users member.go): one row with a button, and the form
// it opens. The same account becomes a member's: their address stays, and
// they choose a username, a name, and a password or a passkey. Loaded
// only for such a guest (home/overview/Layout.tsx).
import { useState, type FormEvent } from 'react'
import { api, ApiError, type Boot } from '../../api/client'
import * as webauthn from '../../lib/webauthn'
import { SettingRow, SettingsGroup } from '../../shell/Sections'
import { Button, Dialog, ErrorText, Field, useAction } from '../../ui/ui'
import { PasswordField } from '../../ui/rarer'

// suggested is a username to start from: the address's part before the @,
// kept to what a username may have.
const suggested = (email: string) => email.toLowerCase().split('@')[0].replace(/[^a-z0-9._-]/g, '').replace(/^[^a-z0-9]+/, '').slice(0, 64)

export default function Join({ boot }: { boot: Boot }) {
  const me = boot.user!
  const [open, setOpen] = useState(false)
  const [passkey, setPasskey] = useState(false)
  const [f, setF] = useState({ username: suggested(me.email), displayName: me.displayName === me.email ? '' : me.displayName, password: '' })
  const { username, displayName } = f
  const join = useAction(async () => {
    if (!passkey) await api('POST', '/me/member', f)
    else {
      const options = await api<Record<string, unknown>>('POST', '/me/member/passkey/begin', { username, displayName })
      const credential = await webauthn.create(options).catch(() => {
        throw new ApiError(400, 'passkey_cancelled', 'No passkey was created')
      })
      await api('POST', '/me/member/passkey/finish', { username, displayName, credential })
    }
    // The whole page anew: a member has other apps, and a new session.
    location.assign('/settings/account')
    await new Promise(() => {}) // the button stays busy until it is gone
  })
  return (
    <SettingsGroup label="Guest account">
      <SettingRow icon="user" title="Guest account"><Button onClick={() => setOpen(true)}>Get a full account</Button></SettingRow>
      <Dialog open={open} title="Get a full account" onClose={() => setOpen(false)}>
        <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void join.run() }}>
          <Field label="Email" type="email" readOnly value={me.email} />
          <Field label="Name" name="name" autoComplete="name" maxLength={128} value={displayName} onChange={(e) => setF({ ...f, displayName: e.target.value })} />
          <Field label="Username" name="username" autoComplete="username" required maxLength={64} pattern="[A-Za-z0-9][A-Za-z0-9._@\-]*"
            autoCapitalize="none" spellCheck={false} value={username} onChange={(e) => setF({ ...f, username: e.target.value })} />
          {!passkey && <PasswordField label="Password" name="new-password" autoComplete="new-password" required minLength={8} maxLength={1024}
            value={f.password} onChange={(e) => setF({ ...f, password: e.target.value })} />}
          <ErrorText error={join.error} />
          <div className="actions">
            {webauthn.supported() && <Button type="button" disabled={join.busy} onClick={() => setPasskey(!passkey)}>{passkey ? 'Use a password instead' : 'Use a passkey instead'}</Button>}
            <Button kind="primary" type="submit" busy={join.busy}>Get account</Button>
          </div>
        </form>
      </Dialog>
    </SettingsGroup>
  )
}

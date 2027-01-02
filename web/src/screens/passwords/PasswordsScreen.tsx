// Passwords (roadmap phase 8): Hearth's own Bitwarden client in front of
// Hearth's Vaultwarden (docs/decisions.md, "Passwords"). This screen picks
// what to draw: setting up a vault the first time, the lock, or the
// unlocked vault. All of the vault's cryptography happens in this page
// (./bw); Hearth's server only relays cipher strings.
import { useEffect, useRef, useState } from 'react'
import type { ScreenProps } from '../../shell/modules'
import { Icon } from '../../ui/icons'
import { AppFrame } from '../../ui/layout'
import { Waiting } from '../../ui/waiting'
import { Button, ErrorText, Field, Loading, Switch, useAction } from '../../ui/ui'
import { loadState, MIN_PASSWORD, setup, touch, unlockWithPassword, unlockWithSignin, useSession, lockedByPerson } from './session'
import { VaultView } from './VaultView'
import './passwords.css'

export default function PasswordsScreen({ path }: ScreenProps) {
  const { state, vault } = useSession()
  const load = useAction(loadState)
  useEffect(() => {
    if (!state) void load.run()
    // Loaded once per tab; settings changes come back from their calls.
  }, [])
  // Any input in Passwords counts as use, for the auto-lock.
  const root = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const el = root.current
    if (!el) return
    el.addEventListener('pointerdown', touch, { passive: true })
    el.addEventListener('keydown', touch)
    return () => {
      el.removeEventListener('pointerdown', touch)
      el.removeEventListener('keydown', touch)
    }
  })

  let body
  if (!state) body = <AppFrame className="pw-gate-frame"><div className="pw-gate"><Waiting error={load.error} retry={load.run} /></div></AppFrame>
  else if (!state.hasVault) body = <Setup deleted={state.vaultDeleted} />
  else if (!vault) body = <Locked />
  else body = <VaultView vault={vault} path={path} />
  return <div ref={root} className="pw-root">{body}</div>
}

// Gate is the card the setup and the lock are drawn in.
function Gate({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <AppFrame className="pw-gate-frame">
      <div className="pw-gate">
        <div className="pw-gate-card">
          <span className="pw-gate-icon"><Icon name="vault" size={30} /></span>
          <h1>{title}</h1>
          {children}
        </div>
      </div>
    </AppFrame>
  )
}

// deleted: the person's vault was deleted in a Bitwarden app.
function Setup({ deleted }: { deleted: boolean }) {
  const [pw, setPw] = useState('')
  const [again, setAgain] = useState('')
  const [signin, setSignin] = useState(true)
  const short = pw.length > 0 && pw.length < MIN_PASSWORD
  const differ = again.length > 0 && again !== pw
  const act = useAction(() => setup(pw, signin))
  return (
    <Gate title="Set up Passwords">
      {deleted && <p className="pw-note" role="status">Your old vault was deleted in a Bitwarden app.</p>}
      <form className="stack" onSubmit={(e) => { e.preventDefault(); if (!short && !differ && pw) void act.run() }}>
        <Field label="Vault password" type="password" autoComplete="new-password" value={pw} onChange={(e) => setPw(e.target.value)} autoFocus
          error={short ? `At least ${MIN_PASSWORD} characters` : undefined} />
        <Field label="Repeat the vault password" type="password" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)}
          error={differ ? 'The two do not match' : undefined} />
        <label className="pw-switch-row">
          <span>Unlock with Hearth's sign-in</span>
          <Switch checked={signin} onChange={setSignin} label="Unlock with Hearth's sign-in" />
        </label>
        <ErrorText error={act.error} />
        <Button kind="primary" type="submit" busy={act.busy} disabled={!pw || short || again !== pw}>Create vault</Button>
      </form>
    </Gate>
  )
}

function Locked() {
  const { state } = useSession()
  const [pw, setPw] = useState('')
  const byPassword = useAction(() => unlockWithPassword(pw))
  const bySignin = useAction(unlockWithSignin)
  // With "Require two-factor" on, a sign-in without one is refused the
  // key (by the server; this only spares the attempt).
  const blocked = !!state?.signinKeyKept && state.settings.unlockNeedsTwoFactor && !state.sessionTwoFactor
  const canSignin = !!state?.signinKeyKept && !blocked
  // Opening Passwords unlocks with Hearth's sign-in by itself, unless the
  // person locked it (or it locked itself) in this tab.
  useEffect(() => {
    if (canSignin && !lockedByPerson()) void bySignin.run()
  }, [])
  if (canSignin && !lockedByPerson() && !bySignin.error) {
    return <AppFrame className="pw-gate-frame"><div className="pw-gate"><Loading /></div></AppFrame>
  }
  return (
    <Gate title="Passwords is locked">
      {canSignin && (
        <>
          <Button kind="primary" icon="lockOpen" busy={bySignin.busy} onClick={() => void bySignin.run()} className="pw-gate-wide">Unlock</Button>
          <ErrorText error={bySignin.error} />
          <div className="pw-or"><span>or</span></div>
        </>
      )}
      {blocked && <p className="pw-note" role="status">This sign-in did not use two-factor, so the vault password is needed.</p>}
      <form className="stack" onSubmit={(e) => { e.preventDefault(); if (pw) void byPassword.run() }}>
        <Field label="Vault password" type="password" autoComplete="current-password" value={pw} onChange={(e) => setPw(e.target.value)} autoFocus={!canSignin} />
        <ErrorText error={byPassword.error} />
        <Button kind={canSignin ? 'secondary' : 'primary'} type="submit" busy={byPassword.busy} disabled={!pw}>Unlock with vault password</Button>
      </form>
    </Gate>
  )
}

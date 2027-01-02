// Settings sections of the core: profile (with mentions by mail), password, two-factor and
// passkeys, app passwords (with the phone profile), sessions and the time zone.
import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { ago, device } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import * as webauthn from '../../lib/webauthn'
import * as browser from '../../shell/mailNotify'
import { lazyScreen, type ScreenProps } from '../../shell/modules'
import { Icon } from '../../ui/icons'
import { SettingRow, SettingsGroup, SettingsPad } from '../../shell/Sections'
import './settings.css'
import { Copy } from '../../ui/copy'
import { ask, Badge, Button, Dialog, Empty, ErrorText, Field, IconButton, Loading, Switch, toast, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import '../../ui/sheet.css'

// Keep the meeting account screen and its request off the profile and
// the first page's list of chunks. It loads only on /settings/meetings.
export const Meetings = lazyScreen(() => import('./Meetings'))
export const Servers = lazyScreen(() => import('./Servers'))

// Each section is registered by its module (modules/settings.ts) and drawn
// by the shared settings screen (shell/Sections.tsx), which loads this file
// when a section is first opened.
export function Profile({ boot, setBoot }: ScreenProps) {
  const u = boot.user!
  const [displayName, setDisplayName] = useState(u.displayName)
  const [email, setEmail] = useState(u.email)
  // A new address is not the account's until the code mailed to it comes
  // back: pending is that address, while its code is awaited.
  const [pending, setPending] = useState('')
  const [code, setCode] = useState('')
  useUsable()
  const save = useAction(async () => {
    const { pendingEmail, ...user } = await api<Schemas['OwnProfile']>('PATCH', '/me/profile', { displayName, email })
    setBoot({ ...boot, user })
    setPending(pendingEmail ?? '')
    setCode('')
    if (!pendingEmail) toast('Saved')
  })
  const confirm = useAction(async () => {
    const user = await api<Schemas['User']>('POST', '/me/email/confirm', { code })
    setBoot({ ...boot, user })
    setEmail(user.email)
    setPending('')
    toast('Saved')
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    void save.run()
  }
  const submitCode = (e: FormEvent) => {
    e.preventDefault()
    void confirm.run()
  }
  return (
    <div className="stack">
      <SettingsGroup title="Your details">
      <SettingsPad>
      <form className="stack narrow" onSubmit={submit}>
        {/* The username cannot change: shown as text, not as a field one cannot type in. */}
        <div className="field"><span className="field-name">Username</span><span className="field-value">{u.username}</span></div>
        <Field label="Display name" maxLength={128} value={displayName} onChange={(e) => setDisplayName(e.target.value)} autoComplete="name" />
        {/* Nor can a guest's address: it is what was shared with. */}
        {u.kind === 'guest'
          ? <div className="field"><span className="field-name">Email</span><span className="field-value">{u.email}</span></div>
          : <Field label="Email" type="email" maxLength={254} value={email} onChange={(e) => setEmail(e.target.value)} autoComplete="email" />}
        <ErrorText error={save.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Save</Button></div>
      </form>
      </SettingsPad>
      {pending && (
        <SettingsPad>
        <form className="stack narrow" onSubmit={submitCode}>
          <Field label={`Code sent to ${pending}`} inputMode="numeric" autoComplete="one-time-code" maxLength={6} required autoFocus
            value={code} onChange={(e) => setCode(e.target.value)} />
          <ErrorText error={confirm.error} />
          <div className="actions"><Button kind="primary" type="submit" busy={confirm.busy}>Confirm</Button></div>
        </form>
        </SettingsPad>
      )}
      </SettingsGroup>
      <SettingsGroup title="Alerts">
        <BrowserNotifications />
        <MentionMail />
      </SettingsGroup>
    </div>
  )
}

// BrowserNotifications is this browser's switch for Hearth's notifications
// (the bell, new mail, calls), sent by Web Push and shown by the service
// worker (shell/webPush.ts). The browser asks first; once it refuses, only
// its own site settings can allow them again.
function BrowserNotifications() {
  const [permission, setPermission] = useState(browser.permission())
  const [on, setOn] = useState(browser.enabled() && permission === 'granted')
  const turn = useAction(async (want: boolean) => {
    browser.setEnabled(want)
    if (want) {
      browser.markAsked()
      const answer = await (await import('../../shell/webPush')).subscribe()
      setPermission(answer)
      want = answer === 'granted'
    }
    setOn(want)
  })
  return (
    <>
      <SettingRow icon="bell" title="Notifications in this browser" detail={permission === 'denied' ? 'Blocked in this browser' : undefined}>
        <Switch label="Notifications in this browser" checked={on} disabled={!browser.supported || permission === 'denied' || turn.busy}
          onChange={(want) => void turn.run(want)} />
      </SettingRow>
      <ErrorText error={turn.error} />
    </>
  )
}

// MentionMail is whether a mention in a comment is mailed as well as
// shown under the bell (internal/notifications, Prefs); saved at once.
function MentionMail() {
  const { data, error, reload, setData } = useData(() => api<Schemas['NotificationPrefs']>('GET', '/me/notification-prefs'))
  const save = useAction(async (on: boolean) => setData(await api<Schemas['NotificationPrefs']>('PUT', '/me/notification-prefs', { mailMentions: on })))
  if (!data) return error ? <Waiting error={error} retry={reload} /> : null
  return (
    <>
      <SettingRow icon="mail" title="Email me mentions">
        <Switch label="Email me mentions" checked={data.mailMentions} disabled={save.busy} onChange={(on) => void save.run(on)} />
      </SettingRow>
      <ErrorText error={save.error} />
    </>
  )
}

export function Password() {
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [again, setAgain] = useState('')
  useUsable()
  const save = useAction(async () => {
    await api('POST', '/me/password', { current, new: next })
    setCurrent('')
    setNext('')
    setAgain('')
    toast('Password changed')
  })
  const mismatch = again !== '' && again !== next
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!mismatch) void save.run()
  }
  return (
    <SettingsGroup label="Change password">
    <SettingsPad>
    <form className="stack narrow" onSubmit={submit}>
      <Field label="Current password" type="password" autoComplete="current-password" required value={current} onChange={(e) => setCurrent(e.target.value)} />
      <Field label="New password" type="password" autoComplete="new-password" required minLength={8} value={next} onChange={(e) => setNext(e.target.value)} />
      <Field label="New password again" type="password" autoComplete="new-password" required value={again} onChange={(e) => setAgain(e.target.value)}
        error={mismatch ? 'Does not match' : undefined} />
      <ErrorText error={save.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Change password</Button></div>
    </form>
    </SettingsPad>
    </SettingsGroup>
  )
}

export function Security() {
  const { data, error, reload } = useData(() => api<Schemas['Security']>('GET', '/me/security'))
  const [setup, setSetup] = useState(false)
  const [codes, setCodes] = useState<string[] | null>(null)
  const [renaming, setRenaming] = useState<Schemas['Passkey'] | null>(null)
  const [newName, setNewName] = useState('')
  const act = useAction(async (fn: () => Promise<unknown>) => { await fn(); await reload() })
  useUsable(data !== null)
  if (!data) return <Waiting error={error} retry={reload} />

  const disableTOTP = () => act.run(async () => {
    if (await ask('Turn off the authenticator app?', 'Turn off')) await api('DELETE', '/me/totp')
  })
  const newCodes = () => act.run(async () => {
    if (data.backupCodes.total > 0 && !(await ask('Replace your backup codes? The old ones stop working.', 'Replace', false))) return
    setCodes((await api<Schemas['CodesOutputBody']>('POST', '/me/backup-codes')).codes ?? [])
  })
  const addPasskey = () => act.run(async () => {
    const opts = await api<any>('POST', '/me/passkeys/begin')
    const answer = await webauthn.create(opts)
    const name = guessName()
    await api('POST', `/me/passkeys/finish?name=${encodeURIComponent(name)}`, undefined, { raw: JSON.stringify(answer) })
    toast('Passkey added')
  })
  const removePasskey = (p: Schemas['Passkey']) => act.run(async () => {
    if (await ask(`Remove the passkey ${p.name}?`, 'Remove')) await api('DELETE', `/me/passkeys/${p.id}`)
  })
  const rename = () => act.run(async () => {
    if (renaming && newName.trim()) await api('PATCH', `/me/passkeys/${renaming.id}`, { name: newName.trim() })
    setRenaming(null)
  })
  const passkeys = data.passkeys ?? []

  return (
    <div className="stack">
      <ErrorText error={act.error instanceof DOMException ? null : act.error} />
      <SettingsGroup label="Ways to sign in">
      <SettingRow icon="device" title="Authenticator app" detail={data.totp ? 'Codes from an app on your phone' : 'Not set up'}>
        {data.totp ? (
          <><Badge tone="ok">On</Badge><Button onClick={disableTOTP}>Turn off</Button></>
        ) : <Button kind="primary" onClick={() => setSetup(true)}>Set up</Button>}
      </SettingRow>

      <SettingRow icon="fingerprint" title="Passkeys" detail={passkeys.length ? `${passkeys.length} saved` : 'None yet'}
        block={passkeys.length > 0 && (
          <ul className="list compact">
            {passkeys.map((p) => (
              <li key={p.id}>
                <span className="list-main"><span className="list-text"><span className="list-title">{p.name}</span><span className="muted">Last used {ago(p.lastUsedAt).toLowerCase()}</span></span></span>
                <IconButton icon="settings" label={`Rename ${p.name}`} onClick={() => { setNewName(p.name); setRenaming(p) }} />
                <IconButton icon="trash" label={`Remove ${p.name}`} onClick={() => removePasskey(p)} />
              </li>
            ))}
          </ul>
        )}>
        {webauthn.supported() && <Button icon="plus" onClick={addPasskey} busy={act.busy}>Add passkey</Button>}
      </SettingRow>

      <KerberosLink />

      <SettingRow icon="list" title="Backup codes" detail={data.backupCodes.total > 0 ? `${data.backupCodes.unused} of ${data.backupCodes.total} left` : 'None made'}>
        <Button onClick={newCodes}>{data.backupCodes.total > 0 ? 'New codes' : 'Make codes'}</Button>
      </SettingRow>
      </SettingsGroup>

      <Dialog open={renaming !== null} title="Rename passkey" onClose={() => setRenaming(null)}>
        <form className="stack" onSubmit={(e) => { e.preventDefault(); void rename() }}>
          <Field label="Name" required maxLength={64} value={newName} onChange={(e) => setNewName(e.target.value)} autoFocus />
          <div className="actions"><Button kind="primary" type="submit">Save</Button></div>
        </form>
      </Dialog>
      <TOTPSetup open={setup} onClose={() => setSetup(false)} onDone={(c) => { setSetup(false); if (c.length) setCodes(c); void reload(); toast('Authenticator app on') }} />
      <Dialog open={codes !== null} title="Backup codes" onClose={() => setCodes(null)}>
        <ol className="codes">{codes?.map((c) => <li key={c}><code>{c}</code></li>)}</ol>
        <div className="actions">
          <Button icon="copy" onClick={() => navigator.clipboard?.writeText((codes ?? []).join('\n')).then(() => toast('Copied'))}>Copy</Button>
          <Button kind="primary" onClick={() => setCodes(null)}>Done</Button>
        </div>
      </Dialog>
    </div>
  )
}

// KerberosLink is the account's link to the computer's Kerberos sign-in,
// shown while Kerberos is on: an account Kerberos did not make is reached
// by a ticket only once it is linked (docs/decisions.md, 2026-12-07). Link
// is one request the browser answers with its ticket (HTTP Negotiate).
function KerberosLink() {
  const { data, reload } = useData(() => api<Schemas['KerberosOwnOutputBody']>('GET', '/me/kerberos-link'))
  const act = useAction(async (fn: () => Promise<unknown>) => { await fn(); await reload() })
  if (!data?.on) return null
  const link = () => act.run(async () => {
    await api('POST', '/me/kerberos-link')
    toast('Linked')
  })
  const unlink = () => act.run(async () => {
    if (await ask('Unlink Kerberos? This computer\'s sign-in no longer opens this account.', 'Unlink')) await api('DELETE', '/me/kerberos-link')
  })
  return (
    <SettingRow icon="monitor" title="Kerberos" detail={data.link ? data.link.principal : 'Not linked'} block={act.error ? <ErrorText error={act.error} /> : undefined}>
      {data.link ? <Button onClick={unlink} busy={act.busy}>Unlink</Button> : <Button onClick={link} busy={act.busy}>Link this computer</Button>}
    </SettingRow>
  )
}

// deviceKind is the kind of device this browser runs on, '' when it
// cannot tell: what a new passkey or a phone profile is named after.
function deviceKind() {
  const ua = navigator.userAgent
  return /iPhone/.test(ua) ? 'iPhone' : /iPad/.test(ua) ? 'iPad' : /Android/.test(ua) ? 'Android' : /Mac/.test(ua) ? 'Mac'
    : /Windows/.test(ua) ? 'Windows' : /Linux/.test(ua) ? 'Linux' : ''
}

// guessName names a new passkey after the device it was made on.
function guessName() {
  return deviceKind() || 'Passkey'
}

function TOTPSetup({ open, onClose, onDone }: { open: boolean; onClose: () => void; onDone: (codes: string[]) => void }) {
  const [setup, setSetup] = useState<Schemas['TOTPSetup'] | null>(null)
  const [code, setCode] = useState('')
  const begin = useAction(async () => setSetup(await api<Schemas['TOTPSetup']>('POST', '/me/totp/begin')))
  const confirm = useAction(async () => {
    const r = await api<Schemas['CodesOutputBody']>('POST', '/me/totp/confirm', { code })
    setSetup(null)
    setCode('')
    onDone(r.codes ?? [])
  })
  useEffect(() => {
    if (open) void begin.run()
    // begin is a fresh function each render; opening is what matters.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])
  const close = () => {
    setSetup(null)
    setCode('')
    begin.setError(null)
    onClose()
  }
  return (
    <Dialog open={open} title="Authenticator app" onClose={close}>
      {!setup ? (begin.error ? <ErrorText error={begin.error} /> : <Loading />) : (
        <form className="stack" onSubmit={(e) => { e.preventDefault(); void confirm.run() }}>
          <img className="qr" alt="QR code" src={'data:image/svg+xml;utf8,' + encodeURIComponent(setup.qr)} width={200} height={200} />
          <Copy value={setup.secret} label="Secret" />
          <Field label="Code" inputMode="numeric" autoComplete="one-time-code" required maxLength={7} value={code} onChange={(e) => setCode(e.target.value)} autoFocus />
          <ErrorText error={confirm.error} />
          <div className="actions"><Button kind="primary" type="submit" busy={confirm.busy}>Turn on</Button></div>
        </form>
      )}
    </Dialog>
  )
}

// What an app password opens, as the server stores it and as the screen
// names it (internal/auth scope.go).
const scopeNames: Record<Schemas['AppPassword']['scope'], string> = { dav: 'Files and DAV', mail: 'Mail' }

export function AppPasswords() {
  const { data, error, reload } = useData(() => api<Schemas['Security']>('GET', '/me/security'))
  const [name, setName] = useState('')
  const [scope, setScope] = useState<Schemas['AppPassword']['scope']>('dav')
  // The one mailbox a Mail password opens; '' for every mailbox the
  // person owns.
  const [mailbox, setMailbox] = useState('')
  const [made, setMade] = useState<Schemas['NewAppPasswordOutputBody'] | null>(null)
  const [android, setAndroid] = useState(false)
  const create = useAction(async () => {
    setMade(await api<Schemas['NewAppPasswordOutputBody']>('POST', '/me/app-passwords', { name, scope, ...(scope === 'mail' && mailbox ? { mailbox } : {}) }))
    setName('')
    // Back to the usual choice, so the next one is not made for mail unnoticed.
    setScope('dav')
    setMailbox('')
    await reload()
  })
  const revoke = useAction(async (a: Schemas['AppPassword']) => {
    if (!(await ask(`Revoke ${a.name}? That device signs out.`, 'Revoke'))) return
    await api('DELETE', `/me/app-passwords/${a.id}`)
    await reload()
  })
  useUsable(data !== null)
  const list = data?.appPasswords ?? []
  const mailboxes = data?.mailboxes ?? []
  return (
    <div className="stack">
      <SettingsGroup label="Phone profile">
        <PhoneProfile onMade={reload} />
      </SettingsGroup>
      <SettingsGroup title="New device">
      <SettingsPad>
      <form className="inline-form" onSubmit={(e) => { e.preventDefault(); void create.run() }}>
        <Field label="Device name" required maxLength={64} value={name} onChange={(e) => setName(e.target.value)} placeholder="Laptop" />
        {/* Mail passwords only where one can sign in: the server says so
            (the channel to Hearth Mail set up, a native mailbox). */}
        {data?.mailScope && (
          <div className="field fit">
            <label htmlFor="ap-scope">For</label>
            <select id="ap-scope" value={scope} onChange={(e) => setScope(e.target.value as typeof scope)}>
              {Object.entries(scopeNames).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
            </select>
          </div>
        )}
        {/* With several mailboxes, a Mail password opens them all or one. */}
        {scope === 'mail' && mailboxes.length > 1 && (
          <div className="field fit">
            <label htmlFor="ap-mailbox">Mailbox</label>
            <select id="ap-mailbox" value={mailbox} onChange={(e) => setMailbox(e.target.value)}>
              <option value="">All mailboxes</option>
              {mailboxes.map((m) => <option key={m} value={m}>{m}</option>)}
            </select>
          </div>
        )}
        <Button kind="primary" type="submit" icon="plus" busy={create.busy}>Create</Button>
        {/* Offered only where a phone can sign in to mail: the server names
            Hearth Mail's host only then (mailServer, with mailScope). */}
        {data?.mailServer && <Button type="button" icon="device" onClick={() => setAndroid(true)}>Set up Android</Button>}
      </form>
      </SettingsPad>
      </SettingsGroup>
      <ErrorText error={create.error || revoke.error} />
      {data === null ? <Waiting error={error} retry={reload} /> : list.length === 0 ? <Empty icon="key" text="No app passwords" /> : (
        <ul className="list">
          {list.map((a) => (
            <li key={a.id}>
              <span className="list-main"><span className="list-icon"><Icon name="key" /></span><span className="list-text">
                <span className="list-title">{a.name}</span>
                <span className="muted">{scopeNames[a.scope]}{a.mailbox ? ` · ${a.mailbox}` : ''} · {a.lastUsedAt ? `Used ${ago(a.lastUsedAt).toLowerCase()}${a.lastUsedIp ? ' · ' + a.lastUsedIp : ''}` : 'Not used yet'}</span>
              </span></span>
              <Button kind="ghost" onClick={() => revoke.run(a)}>Revoke</Button>
            </li>
          ))}
        </ul>
      )}
      <Dialog open={made !== null} title={made?.appPassword.name ?? ''} onClose={() => setMade(null)}>
        {made && (
          <div className="stack">
            <Copy value={made.loginName} label="Username" />
            <Copy value={made.secret} label="App password" />
            <div className="actions"><Button kind="primary" onClick={() => setMade(null)}>Done</Button></div>
          </div>
        )}
      </Dialog>
      {data?.mailServer && <AndroidMail open={android} server={data.mailServer} onClose={() => setAndroid(false)} onMade={reload} />}
    </div>
  )
}

// profileMax is the most mailboxes one profile carries (the server's
// mailprov.ProfileMailboxMax and the operation's maxItems).
const profileMax = 20

// PhoneProfile downloads the phone's configuration profile: contacts and
// calendars on a new app password, and the chosen Hearth Mail mailboxes
// as Exchange accounts (the same profile the native app makes). The
// server offers the mailboxes already ticked; with none offered the
// download starts at once. Safari on an iPhone then offers to install
// it. Making one needs a recent password confirmation, which the API
// client asks for (confirm_required).
function PhoneProfile({ onMade }: { onMade: () => Promise<void> | void }) {
  const [boxes, setBoxes] = useState<Schemas['ProfileMailbox'][] | null>(null)
  const [chosen, setChosen] = useState<Set<number>>(new Set())
  const make = useAction(async (mailboxes: number[]) => {
    const r = await api<Schemas['DavProfileOutputBody']>('POST', '/me/dav-profile', { device: deviceKind() || 'Phone', mailboxes })
    setBoxes(null)
    // The list first: Safari (WebKit) cancels a request still running
    // when the page starts a navigation, even one that ends as a
    // download, so the new app password would not show.
    await onMade()
    // The link answers the profile as an attachment: the page stays.
    location.assign(r.url)
  })
  const open = useAction(async () => {
    const r = await api<Schemas['DavProfileMailboxesOutputBody']>('GET', '/me/dav-profile/mailboxes')
    if (r.mailboxes.length === 0) return make.run([])
    setChosen(new Set(r.mailboxes.filter((m) => m.chosen).map((m) => m.id)))
    setBoxes(r.mailboxes)
  })
  const toggle = (id: number, on: boolean) => {
    const next = new Set(chosen)
    if (on) next.add(id)
    else next.delete(id)
    setChosen(next)
  }
  return (
    <>
      <SettingRow icon="device" title="Phone profile" detail="Contacts, calendars and mail for an iPhone or iPad">
        <Button icon="download" busy={open.busy || make.busy} onClick={() => void open.run()}>Download</Button>
      </SettingRow>
      <ErrorText error={open.error || (boxes === null ? make.error : null)} />
      <Dialog open={boxes !== null} title="Phone profile" onClose={() => setBoxes(null)}>
        {boxes && (
          <div className="stack">
            <div>
              {boxes.map((m) => (
                <label key={m.id} className="setting">
                  <span className="setting-label">{m.address}</span>
                  <input type="checkbox" className="switch-box" checked={chosen.has(m.id)}
                    disabled={!chosen.has(m.id) && chosen.size >= profileMax} onChange={(e) => toggle(m.id, e.target.checked)} />
                </label>
              ))}
            </div>
            <ErrorText error={make.error} />
            <div className="actions">
              <Button kind="primary" icon="download" busy={make.busy}
                onClick={() => void make.run(boxes.filter((m) => chosen.has(m.id)).map((m) => m.id))}>Download</Button>
            </div>
          </div>
        )}
      </Dialog>
    </>
  )
}

// AndroidMail fills in a phone's own Exchange setup (the Gmail app on
// Android): the native mailbox's address, Hearth Mail's host and a Mail
// app password made for that phone. The password is made through the
// ordinary App passwords route, so it needs a recent password
// confirmation (the api client asks for it), shows in the list and is
// revoked there. It is kept only while the dialog is open: closing
// forgets it, and opening again makes a new one.
function AndroidMail({ open, server, onClose, onMade }: { open: boolean; server: string; onClose: () => void; onMade: () => Promise<unknown> }) {
  const [name, setName] = useState('')
  const [made, setMade] = useState<Schemas['NewAppPasswordOutputBody'] | null>(null)
  const create = useAction(async () => {
    setMade(await api<Schemas['NewAppPasswordOutputBody']>('POST', '/me/app-passwords', { name: name.trim() || 'Android', scope: 'mail' }))
    await onMade()
  })
  const close = () => {
    setMade(null)
    setName('')
    create.setError(null)
    onClose()
  }
  return (
    <Dialog open={open} title="Set up Android" onClose={close}>
      {made ? (
        <div className="stack">
          {/* Each value under the name the phone's setup asks it by. */}
          {([['Email', made.loginName], ['Server', server], ['Password', made.secret]] as const).map(([label, value]) => (
            <div className="field" key={label}>
              <label aria-hidden="true">{label}</label>
              <Copy value={value} label={label} />
            </div>
          ))}
          <div className="actions"><Button kind="primary" onClick={close}>Done</Button></div>
        </div>
      ) : (
        <form className="stack" onSubmit={(e) => { e.preventDefault(); void create.run() }}>
          <Field label="Device name" maxLength={64} value={name} onChange={(e) => setName(e.target.value)} placeholder="Android" autoFocus />
          <ErrorText error={create.error} />
          <div className="actions"><Button kind="primary" type="submit" busy={create.busy}>Create</Button></div>
        </form>
      )}
    </Dialog>
  )
}

export function Sessions() {
  const { data, error, reload } = useData(() => api<Schemas['Security']>('GET', '/me/security'))
  const act = useAction(async (id: string) => {
    await api('DELETE', `/me/sessions/${encodeURIComponent(id)}`)
    await reload()
  })
  const wipe = useAction(async () => {
    if (!(await ask('Sign out everywhere, remove every app password and sync device, and have the apps delete Hearth\'s data?', 'Wipe'))) return
    await api('POST', '/me/wipe')
    location.assign('/')
  })
  useUsable(data !== null)
  if (!data) return <Waiting error={error} retry={reload} />
  const sessions = data.sessions ?? []
  return (
    <div className="stack">
      <ErrorText error={act.error} />
      <ul className="list">
        {sessions.map((s) => (
          <li key={s.id}>
            <span className="list-main"><span className="list-icon"><Icon name={/Mobile|Android|iPhone/.test(s.userAgent) ? 'device' : 'monitor'} /></span>
              <span className="list-text">
                <span className="list-title">{device(s.userAgent)} {s.current && <Badge tone="accent">This browser</Badge>}</span>
                <span className="muted">{s.ip || 'Unknown address'} · {s.current ? 'Now' : ago(s.lastSeen)}</span>
              </span>
            </span>
            {!s.current && <Button kind="ghost" onClick={() => act.run(s.id)}>Sign out</Button>}
          </li>
        ))}
      </ul>
      {sessions.length > 1 && <div className="actions"><Button onClick={() => act.run('others')}>Sign out all other browsers</Button></div>}
      {/* A lost device (O9): everything ends, this browser too, and the
          apps delete Hearth's data when they next connect. */}
      <SettingsGroup label="Lost device">
        <SettingRow icon="alert" title="Lost device" detail="Ends every session and removes Hearth's data from the apps">
          <Button kind="danger" onClick={() => void wipe.run()}>Wipe all my devices</Button>
        </SettingRow>
      </SettingsGroup>
      <ErrorText error={wipe.error} />
    </div>
  )
}

// TimeZone is the zone calendars, all-day events and reminders are read
// in. Empty follows the browser (and UTC for apps that cannot tell).
export function TimeZone() {
  const browser = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  const [zone, setZone] = useState<string | null>(null)
  const [error, setError] = useState<unknown>(null)
  const load = () => api<{ timeZone: string }>('GET', '/me/timezone').then((r) => setZone(r.timeZone), setError)
  useEffect(() => { void load() }, [])
  useUsable(zone !== null || error !== null)
  const zones = useMemo(() => {
    const f = (Intl as unknown as { supportedValuesOf?: (k: string) => string[] }).supportedValuesOf
    const list = f ? f('timeZone') : []
    return list.includes('UTC') ? list : ['UTC', ...list]
  }, [])
  const save = useAction(async () => {
    await api('PUT', '/me/timezone', { timeZone: zone ?? '' })
    toast('Saved')
  })
  if (zone === null) return <Waiting error={error} retry={load} />
  return (
    <SettingsGroup label="Time zone">
    <SettingsPad>
    <form className="stack narrow" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
      <div className="field">
        <label htmlFor="tz">Time zone</label>
        <select id="tz" value={zone} onChange={(e) => setZone(e.target.value)}>
          <option value="">This device's ({browser.replace(/_/g, ' ')})</option>
          {zones.map((z) => <option key={z} value={z}>{z.replace(/_/g, ' ')}</option>)}
        </select>
      </div>
      <ErrorText error={save.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Save</Button></div>
    </form>
    </SettingsPad>
    </SettingsGroup>
  )
}

// The works Hearth shows from others, with their licences: what the
// licences ask to be credited where the work is used (the reader's Look
// up names its sources too). The software's own credits are in
// NOTICE.
const CREDITS: { name: string; href: string; by: string; licence: string; licenceHref: string; note?: string }[] = [
  {
    name: 'Open English WordNet', href: 'https://en-word.net/', by: 'the Open English WordNet team, from Princeton WordNet',
    licence: 'CC BY 4.0', licenceHref: 'https://creativecommons.org/licenses/by/4.0/', note: 'Look up: definitions and examples',
  },
  {
    name: 'Wiktionary', href: 'https://en.wiktionary.org/', by: 'Wiktionary contributors, through kaikki.org (Tatu Ylonen, Wiktextract)',
    licence: 'CC BY-SA 4.0', licenceHref: 'https://creativecommons.org/licenses/by-sa/4.0/',
    note: 'Look up: words in Spanish, French and English; entries grouped by sense and long notes shortened',
  },
  {
    name: 'LibreTranslate', href: 'https://libretranslate.com/', by: 'LibreTranslate contributors; Argos Translate and OPUS-MT models',
    licence: 'AGPL-3.0', licenceHref: 'https://www.gnu.org/licenses/agpl-3.0.html', note: 'Look up: translation of phrases, run unchanged on this server',
  },
]

// About lists those works and their licences.
export function About() {
  useUsable()
  return (
    <SettingsGroup label="Works and licences">
    <ul className="about-credits">
      {CREDITS.map((c) => (
        <li key={c.name} className="setting setting-block">
          <a href={c.href} target="_blank" rel="noreferrer" className="about-name">{c.name}</a>
          <span className="muted">{c.by}</span>
          <a href={c.licenceHref} target="_blank" rel="noreferrer" className="about-licence">{c.licence}</a>
          {c.note && <span className="muted">{c.note}</span>}
        </li>
      ))}
    </ul>
    </SettingsGroup>
  )
}

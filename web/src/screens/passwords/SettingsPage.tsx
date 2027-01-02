// Passwords settings: how the vault unlocks and locks, the clipboard, the
// address and sign-in name for Bitwarden's own apps, a new vault
// password, and import and export (read and written in this page only).
import { useRef, useState } from 'react'
import { api } from '../../api/client'
import { Button, ErrorText, Field, Page, Switch, toast, useAction } from '../../ui/ui'
import { b64 } from './bw/bytes'
import { exportPlain, exportProtected, NeedPassword, parseImport, type Parsed } from './bw/transfer'
import type { Vault } from './bw/vault'
import { argon2 } from './bw/kdf'
import { copy } from './parts'
import { TwoFactorSettings } from './TwoFactorSettings'
import { deriveFor, MIN_PASSWORD, setState, useSession, type Settings, type State } from './session'
import '../../ui/shared.css'

const AUTO_LOCK = [1, 5, 15, 30, 60, 240]
const CLIPBOARD = [0, 10, 20, 30, 60, 120]
const minutes = (n: number) => (n < 60 ? `${n} min` : `${n / 60} h`)

export function SettingsPage({ vault: v }: { vault: Vault }) {
  const { state } = useSession()
  // Changes are saved one after another, each on top of the one before
  // it, and the screen shows them at once. Built from the last answer
  // instead, a second change made before the first was saved sent the
  // first setting's old value back and undid it.
  const [shown, setShown] = useState<Settings | null>(null)
  const latest = useRef<Settings | null>(null)
  const queue = useRef<Promise<unknown>>(Promise.resolve())
  const save = useAction(async (change: Partial<Settings>, withKey: boolean) => {
    const next = { ...(latest.current ?? state!.settings), ...change }
    latest.current = next
    setShown(next)
    const put = queue.current.catch(() => {}).then(() =>
      api<State>('PUT', '/passwords/settings', { settings: next, userKey: withKey ? b64(v.userKeyBytes) : undefined }))
    queue.current = put
    try {
      const answer = await put
      // Only the newest change's answer is the settings as they stand.
      if (latest.current === next) setState(answer)
    } finally {
      if (latest.current === next) {
        latest.current = null
        setShown(null)
      }
    }
  })
  if (!state) return null
  const s = shown ?? state.settings
  return (
    <Page title="Passwords settings">
      <div className="pw-page pw-settings">
        <section className="pw-set">
          <h2>Unlocking</h2>
          <label className="pw-switch-row">
            <span>Unlock with Hearth's sign-in</span>
            <Switch checked={s.unlockWithSignin} disabled={save.busy} label="Unlock with Hearth's sign-in"
              onChange={(on) => void save.run({ unlockWithSignin: on }, on)} />
          </label>
          <div className="pw-set-row">
            <label htmlFor="pw-autolock">Lock after</label>
            <select id="pw-autolock" value={s.autoLockMinutes} onChange={(e) => void save.run({ autoLockMinutes: Number(e.target.value) as Settings['autoLockMinutes'] }, false)}>
              {AUTO_LOCK.map((n) => <option key={n} value={n}>{minutes(n)} without use</option>)}
            </select>
          </div>
          <div className="pw-set-row">
            <label htmlFor="pw-clip">Clear copied values</label>
            <select id="pw-clip" value={s.clipboardSeconds} onChange={(e) => void save.run({ clipboardSeconds: Number(e.target.value) as Settings['clipboardSeconds'] }, false)}>
              {CLIPBOARD.map((n) => <option key={n} value={n}>{n === 0 ? 'Never' : `After ${n} s`}</option>)}
            </select>
          </div>
          <ErrorText error={save.error} />
        </section>

        <TwoFactorSettings vault={v} />

        {state.publicUrl && (
          <section className="pw-set">
            <h2>Bitwarden apps</h2>
            <div className="pw-set-row"><span>Server</span><code>{state.publicUrl}</code><Button kind="ghost" icon="copy" onClick={() => void copy(state.publicUrl, 'Server')}>Copy</Button></div>
            <div className="pw-set-row"><span>Sign-in name</span><code>{state.email}</code><Button kind="ghost" icon="copy" onClick={() => void copy(state.email, 'Sign-in name')}>Copy</Button></div>
          </section>
        )}

        <ChangePassword vault={v} email={state.email} />
        <Import vault={v} />
        <Export vault={v} />
      </div>
    </Page>
  )
}

function ChangePassword({ vault: v, email }: { vault: Vault; email: string }) {
  const [old, setOld] = useState('')
  const [next, setNext] = useState('')
  const [again, setAgain] = useState('')
  const act = useAction(async () => {
    const before = await deriveFor(old, email, v.kdf)
    before.stretched.raw.fill(0)
    const after = await deriveFor(next, email, v.kdf)
    try {
      await v.changePassword(before.hash, after)
    } finally {
      after.stretched.raw.fill(0)
    }
    setOld('')
    setNext('')
    setAgain('')
    toast('Vault password changed')
  })
  const short = next.length > 0 && next.length < MIN_PASSWORD
  return (
    <section className="pw-set">
      <h2>Vault password</h2>
      <form className="stack pw-narrow" onSubmit={(e) => { e.preventDefault(); if (old && next.length >= MIN_PASSWORD && next === again) void act.run() }}>
        <Field label="Current vault password" type="password" autoComplete="current-password" value={old} onChange={(e) => setOld(e.target.value)} />
        <Field label="New vault password" type="password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)}
          error={short ? `At least ${MIN_PASSWORD} characters` : undefined} />
        <Field label="Repeat the new vault password" type="password" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)}
          error={again && again !== next ? 'The two do not match' : undefined} />
        <ErrorText error={act.error} />
        <div><Button type="submit" busy={act.busy} disabled={!old || next.length < MIN_PASSWORD || next !== again}>Change vault password</Button></div>
      </form>
    </section>
  )
}

// Import reads a Bitwarden or Passwords export here, shows what
// it found, and adds it to the personal vault.
function Import({ vault: v }: { vault: Vault }) {
  const [file, setFile] = useState<{ name: string; text: string } | null>(null)
  const [needPw, setNeedPw] = useState(false)
  const [pw, setPw] = useState('')
  const [parsed, setParsed] = useState<Parsed | null>(null)
  const read = useAction(async (f: { name: string; text: string }, password?: string) => {
    try {
      setParsed(await parseImport(f.name, f.text, { password, argon2, accountKey: v.accountKey }))
      setNeedPw(false)
    } catch (e) {
      if (e instanceof NeedPassword) return setNeedPw(true)
      throw e
    }
  })
  const run = useAction(async () => {
    await v.importItems(parsed!.items, parsed!.folders)
    toast(`${parsed!.items.length} imported`)
    setParsed(null)
    setFile(null)
    setPw('')
  })
  return (
    <section className="pw-set">
      <h2>Import</h2>
      <div className="pw-narrow stack">
        <input type="file" accept=".json,.csv,application/json,text/csv" aria-label="Export file" onChange={async (e) => {
          const f = e.target.files?.[0]
          e.target.value = ''
          setParsed(null)
          setNeedPw(false)
          if (!f) return
          run.setError(null)
          const loaded = { name: f.name, text: await f.text() }
          setFile(loaded)
          void read.run(loaded)
        }} />
        {needPw && file && (
          <form className="pw-input-row" onSubmit={(e) => { e.preventDefault(); void read.run(file, pw) }}>
            <input type="password" aria-label="The file's password" placeholder="The file's password" value={pw} onChange={(e) => setPw(e.target.value)} autoFocus />
            <Button type="submit" busy={read.busy} disabled={!pw}>Open</Button>
          </form>
        )}
        <ErrorText error={read.error || run.error} />
        {parsed && (
          <div className="pw-import-found">
            <p><strong>{parsed.items.length}</strong> items · {parsed.format}{new Set(parsed.folders.filter(Boolean)).size ? ` · ${new Set(parsed.folders.filter(Boolean)).size} folders` : ''}</p>
            <ul>{parsed.items.slice(0, 5).map((it, i) => <li key={i}>{it.name}</li>)}{parsed.items.length > 5 && <li className="muted">…</li>}</ul>
            <Button kind="primary" icon="importIn" busy={run.busy} disabled={!parsed.items.length} onClick={() => void run.run()}>Import {parsed.items.length} items</Button>
          </div>
        )}
      </div>
    </section>
  )
}

// Export writes the personal vault as Bitwarden's JSON: protected by a
// password of its own, or plain.
function Export({ vault: v }: { vault: Vault }) {
  const [kind, setKind] = useState<'protected' | 'plain'>('protected')
  const [pw, setPw] = useState('')
  const [again, setAgain] = useState('')
  const act = useAction(async () => {
    const own = v.items.filter((i) => !i.orgId && !i.deletedDate)
    const plain = exportPlain(own, v.folders)
    const text = kind === 'plain' ? plain : await exportProtected(plain, pw, argon2)
    const url = URL.createObjectURL(new Blob([text], { type: 'application/json' }))
    const a = document.createElement('a')
    a.href = url
    a.download = `hearth-passwords-${new Date().toISOString().slice(0, 10)}.json`
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
    setPw('')
    setAgain('')
  })
  const ok = kind === 'plain' || (pw.length >= MIN_PASSWORD && pw === again)
  return (
    <section className="pw-set">
      <h2>Export</h2>
      <form className="stack pw-narrow" onSubmit={(e) => { e.preventDefault(); if (ok) void act.run() }}>
        <div className="segmented" role="tablist" aria-label="Export kind">
          <button type="button" role="tab" aria-selected={kind === 'protected'} onClick={() => setKind('protected')}>With a password</button>
          <button type="button" role="tab" aria-selected={kind === 'plain'} onClick={() => setKind('plain')}>Not encrypted</button>
        </div>
        {kind === 'protected' ? (
          <>
            <Field label="File password" type="password" autoComplete="new-password" value={pw} onChange={(e) => setPw(e.target.value)}
              error={pw && pw.length < MIN_PASSWORD ? `At least ${MIN_PASSWORD} characters` : undefined} />
            <Field label="Repeat the file password" type="password" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)}
              error={again && again !== pw ? 'The two do not match' : undefined} />
          </>
        ) : (
          <p className="pw-warn" role="note">Anyone with this file can read every password in it. Delete it once used.</p>
        )}
        <ErrorText error={act.error} />
        <div><Button type="submit" icon="download" busy={act.busy} disabled={!ok}>Export</Button></div>
      </form>
    </section>
  )
}

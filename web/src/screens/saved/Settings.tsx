// Saved pages' settings: a person's own page archive (Settings, Saved
// pages: ArchiveBox's address, the one suggested filled in, and their own
// API key, never shown again), its test, which names the version and says
// when the key has ended or soon will; and the address the administrators
// suggest (Administration, Saved pages), with, for the few servers that
// need it, where Hearth's server reaches
// it, which alone may be on a private network.
import { useState } from 'react'
import { useData } from '../../lib/data'
import { forget } from '../../lib/seen'
import { useUsable } from '../../lib/usable'
import type { ScreenProps } from '../../shell/modules'
import { SettingRow, SettingsGroup, SettingsPad } from '../../shell/Sections'
import { ask, Badge, Button, ErrorText, Field, Loading, toast, useAction } from '../../ui/ui'
import { PasswordField } from '../../ui/rarer'
import { NotNow } from '../../ui/waiting'
import { kept, savedApi, type Offer, type Status, type Test } from './api'
import './saved.css'

const date = new Intl.DateTimeFormat(undefined, { dateStyle: 'long' })
const nf = new Intl.NumberFormat()

/** Personal connects the person's own archive. */
export function Personal({ boot, setBoot }: ScreenProps) {
  const { data, setData, error, reload } = useData(() => savedApi.status())
  const [answer, setAnswer] = useState<Test | null>(null)
  useUsable(data !== null || error !== null)
  const test = useAction(async () => {
    setAnswer(null)
    setAnswer(await savedApi.test())
    setData(await savedApi.status())
  })
  const disconnect = useAction(async () => {
    if (!(await ask('Disconnect ArchiveBox?', 'Disconnect'))) return
    await savedApi.disconnect()
    kept.list = undefined
    forget('saved:')
    setAnswer(null)
    setData({ ...data!, connected: false, moved: false, url: '', keyExpires: undefined, keyState: undefined })
    setBoot({ ...boot, savedPages: false })
  })
  const connected = (st: Status) => {
    kept.list = undefined
    forget('saved:')
    setData(st)
    setBoot({ ...boot, savedPages: true })
    toast('Connected')
  }
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  if (!data.connected) return <Connect url={data.offeredUrl} onDone={connected} />
  return (
    <div className="stack">
      <SettingsGroup title="ArchiveBox">
        <SettingRow icon="archive" title={data.url} detail="Yours alone: nobody else in Hearth sees it">
          <Button busy={disconnect.busy} onClick={() => void disconnect.run()}>Disconnect</Button>
        </SettingRow>
        <SettingRow icon="key" title="API key" detail={data.keyExpires ? `${data.keyState === 'expired' ? 'Expired' : 'Expires'} on ${date.format(new Date(data.keyExpires))}` : 'Saved'}>
          {data.keyState && <Badge tone="warn">{data.keyState === 'expired' ? 'Expired' : 'Expires soon'}</Badge>}
        </SettingRow>
        {!data.moved && (
          <SettingRow icon="activity" title="Connection" block={answer && <Answer a={answer} />}>
            <Button busy={test.busy} onClick={() => void test.run()}>Test connection</Button>
          </SettingRow>
        )}
      </SettingsGroup>
      <ErrorText error={test.error ?? disconnect.error} />
      {/* The key's last days, or its end: another goes in here, over it. */}
      {data.moved && <p role="status">The archive's address has changed. Connect it again.</p>}
      {(data.moved || data.keyState || (answer && !answer.ok)) && <Connect url={data.url} onDone={(st) => { setAnswer(null); connected(st) }} again />}
    </div>
  )
}

function Answer({ a }: { a: Test }) {
  return (
    <p className="saved-answer" role="status">
      <Badge tone={a.ok ? 'ok' : 'warn'}>{a.ok ? 'OK' : a.problem}</Badge>
      {a.version && <span>ArchiveBox {a.version}</span>}
      {a.ok && <span className="muted">{nf.format(a.pages)} pages, {a.millis} ms</span>}
      {a.keyState === 'soon' && <span>The key expires on {date.format(new Date(a.keyExpires!))}</span>}
    </p>
  )
}

function Connect({ url: first, onDone, again }: { url: string; onDone: (st: Status) => void; again?: boolean }) {
  const [url, setURL] = useState(first)
  const [key, setKey] = useState('')
  const connect = useAction(async () => onDone(await savedApi.connect(url.trim(), key.trim())))
  return (
    <SettingsGroup title={again ? 'New key' : 'ArchiveBox'}>
      <SettingsPad>
        <form className="stack saved-connect" onSubmit={(e) => { e.preventDefault(); void connect.run() }}>
          <Field label="Address" type="url" inputMode="url" autoComplete="url" placeholder="https://archive.example.org" value={url} onChange={(e) => setURL(e.target.value)} required />
          <PasswordField label="API key" autoComplete="off" value={key} onChange={(e) => setKey(e.target.value)} aria-describedby="saved-key-note" required />
          <p id="saved-key-note" className="saved-warning">This connects your own ArchiveBox, for you alone. An ArchiveBox administrator's key can read everything in that ArchiveBox, private pages too.</p>
          <ErrorText error={connect.error} />
          <div className="actions"><Button kind="primary" type="submit" busy={connect.busy}>Connect</Button></div>
        </form>
      </SettingsPad>
    </SettingsGroup>
  )
}

/** Admin sets the address suggested to everyone who connects. */
export function Admin() {
  const { data, setData, error, reload } = useData(() => savedApi.offer())
  const [draft, setDraft] = useState<Offer | null>(null)
  useUsable(data !== null || error !== null)
  const now = draft ?? data
  const save = useAction(async () => {
    setData(await savedApi.setOffer(now!))
    setDraft(null)
    toast('Saved')
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!now) return <Loading />
  return (
    <SettingsGroup title="ArchiveBox">
      <SettingsPad>
        <form className="stack saved-connect" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
          <Field label="Suggested address" type="url" inputMode="url" placeholder="https://archive.example.org" value={now.url} onChange={(e) => setDraft({ ...now, url: e.target.value })} />
          <Field label="Address for Hearth's server (optional)" type="url" inputMode="url" placeholder="The same" value={now.serverUrl} onChange={(e) => setDraft({ ...now, serverUrl: e.target.value })} />
          <p className="saved-warning">Each person connects their own ArchiveBox with their own key. This address is only a suggestion.</p>
          <ErrorText error={save.error} />
          <div className="actions"><Button kind="primary" type="submit" busy={save.busy} disabled={!draft}>Save</Button></div>
        </form>
      </SettingsPad>
    </SettingsGroup>
  )
}

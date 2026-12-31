// Administration, Encryption: how much is encrypted, the master key, and
// how fast end-to-end encryption is on this device. Loaded with Settings'
// part (Settings.tsx), which is built from the same cards.
import { useSyncExternalStore } from 'react'
import { api } from '../api/client'
import { useData } from '../lib/data'
import { SettingRow, SettingsGroup, SettingsPad } from '../shell/Sections'
import { Button, ErrorText, Loading } from '../ui/ui'
import { NotNow } from '../ui/waiting'
import { call } from './client'
import './crypt.css'

export function AdminEncryption() {
  const d = useData(() => api<{ rest: number; e2ee: number; converting: number; reviewed: boolean }>('GET', '/admin/crypt'))
  if (d.error) return <NotNow error={d.error} retry={d.reload} />
  if (!d.data) return <Loading />
  return (
    <div className="stack crypt-settings">
      {!d.data.reviewed && <p className="crypt-note" data-testid="not-reviewed">Not independently reviewed yet: the design and the code of Hearth's encryption have had no outside review. Treat end-to-end encryption as a preview until they have.</p>}
      <SettingsGroup title="Encrypted folders">
        <SettingRow icon="lock" title="Encrypted at rest" detail="Folders and whole accounts"><Figure n={d.data.rest} /></SettingRow>
        <SettingRow icon="shield" title="End to end" detail="Folders"><Figure n={d.data.e2ee} /></SettingRow>
        <SettingRow icon="refresh" title="Converting now" detail="Folders and whole accounts"><Figure n={d.data.converting} /></SettingRow>
      </SettingsGroup>
      <SettingsGroup title="Master key">
        <SettingsPad><p className="muted">Encryption at rest uses keys protected by this server's master key (MASTER_KEY_FILE). Without that file encrypted files cannot be restored: keep a copy of it, apart from the backups.</p></SettingsPad>
      </SettingsGroup>
      <Speed />
    </div>
  )
}

function Figure({ n }: { n: number | string }) {
  return <span className="crypt-figure">{n}</span>
}

// The speed test's run and its last result, kept outside the page: a run
// goes on while one is elsewhere in Hearth, and is there on return.
type Rates = { webEnc: number; webDec: number; wasmEnc: number; wasmDec: number; same: boolean }
type Run = { busy: boolean; rates?: Rates; error?: unknown }
let run: Run = { busy: false }
const watching = new Set<() => void>()

function setRun(next: Run) {
  run = next
  watching.forEach((f) => f())
}

function watch(f: () => void) {
  watching.add(f)
  return () => { watching.delete(f) }
}

// measure seals and opens 256 MiB in memory with WebCrypto (what Hearth
// uses) and with the core's WebAssembly AES, in the encryption worker.
async function measure() {
  if (run.busy) return
  setRun({ busy: true })
  try {
    setRun({ busy: false, rates: await call('bench', { mib: 256 }) })
  } catch (error) {
    setRun({ busy: false, error })
  }
}

function Speed() {
  const { busy, rates, error } = useSyncExternalStore(watch, () => run)
  return (
    <SettingsGroup title="Speed on this device">
      <SettingRow icon="activity" title="End-to-end encryption" detail={<span role="status">{busy ? 'Measuring…' : rates ? 'Measured' : 'Not measured'}</span>}>
        <Button busy={busy} onClick={() => void measure()}>Measure</Button>
      </SettingRow>
      {rates && (
        <>
          <SettingRow title="Encrypt"><Figure n={`${rates.webEnc} MB/s`} /></SettingRow>
          <SettingRow title="Decrypt"><Figure n={`${rates.webDec} MB/s`} /></SettingRow>
          <SettingRow title="Without hardware AES" detail="Encrypt / decrypt"><Figure n={`${rates.wasmEnc} / ${rates.wasmDec} MB/s`} /></SettingRow>
          <SettingRow title="Same bytes as the core"><Figure n={rates.same ? 'Yes' : 'No'} /></SettingRow>
        </>
      )}
      <ErrorText error={error} />
    </SettingsGroup>
  )
}

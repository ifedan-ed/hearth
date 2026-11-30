// A folder's encryption on screen: the Encryption section of its details (off,
// encrypted at rest, end to end; what each means and what stops working),
// and the admin's overview.
import { useEffect, useState } from 'react'
import { api, type Schemas } from '../api/client'
import { useData } from '../lib/data'
import { ask, Button, ErrorText, Loading } from '../ui/ui'
import { call } from './client'
import { createFolder } from './e2ee'
import { KeysGate, NotReviewed } from './Keys'
import './crypt.css'

type Item = Schemas['FileItem']
type Crypt = Schemas['Crypt']

const enc = encodeURIComponent

// What an end-to-end folder cannot do, said plainly wherever one is.
export const E2EE_LIMITS = 'Not available in end-to-end folders: server previews, search, the Copilot, Office editing and the Nextcloud desktop and phone apps.'

// EncryptionSection is the Encryption section of a folder's details.
export function EncryptionSection({ item, onChanged }: { item: Item; onChanged: () => void }) {
  const [crypt, setCrypt] = useState<Crypt | null | undefined>(undefined)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const [e2eeSetup, setE2eeSetup] = useState(false)
  const load = async () => {
    try {
      setCrypt((await api<{ crypt: Crypt | null }>('GET', `/crypt/folder?path=${enc(item.path)}`)).crypt)
    } catch (e) {
      setError(e)
    }
  }
  useEffect(() => {
    void load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [item.path])
  // While a conversion runs, look again now and then: it is the server's
  // background work, and this tab is open only briefly.
  useEffect(() => {
    if (!crypt || crypt.state === 'on') return
    const t = setTimeout(() => void load(), 1500)
    return () => clearTimeout(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [crypt])

  const set = async (mode: 'rest' | 'none') => {
    if (mode === 'none' && !(await ask('Turn encryption off? The files are decrypted on the server in the background.', 'Turn off'))) return
    setBusy(true)
    setError(null)
    try {
      setCrypt((await api<{ crypt: Crypt | null }>('PUT', '/crypt/folder', { path: item.path, mode })).crypt)
      onChanged()
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }

  if (crypt === undefined) return error ? <ErrorText error={error} /> : <Loading />
  const inherited = crypt && !crypt.own
  // One's own files, or a team folder (the server checks the rights).
  const own = !item.foreign || item.mountKind === 'team'
  return (
    <div className="stack crypt-tab">
      <p className="crypt-state" data-testid="crypt-state">
        {!crypt ? 'Not encrypted'
          : crypt.mode === 'e2ee' ? 'End-to-end encrypted'
          : crypt.state === 'encrypting' ? `Encrypting the files already here: ${crypt.done} of ${crypt.total}`
          : crypt.state === 'decrypting' ? `Decrypting: ${crypt.done} of ${crypt.total}`
          : 'Encrypted at rest'}
        {inherited && crypt.root ? ` (by ${crypt.root === '/' ? 'your whole account' : crypt.root})` : ''}
      </p>
      {crypt?.mode === 'e2ee' ? (
        <>
          <p>Files here are encrypted on your device before they are uploaded, names included. Only you and the people you share this folder with can open them; Hearth cannot.</p>
          <p className="muted">{E2EE_LIMITS}</p>
          <NotReviewed />
        </>
      ) : (
        <>
          <p className="muted">Encrypted at rest: every file is stored encrypted, each with its own key, which Hearth protects with its master key. Protects against stolen disks, leaked backups and storage providers. Everything keeps working: previews, search, sharing and the sync apps.</p>
          {own && !inherited && (
            <div className="actions">
              {!crypt ? <Button kind="primary" busy={busy} onClick={() => void set('rest')}>Encrypt at rest</Button>
                : crypt.state === 'on' && <Button busy={busy} onClick={() => void set('none')}>Turn off</Button>}
            </div>
          )}
          {!crypt && !item.foreign && item.path !== '/' && (
            <div className="stack crypt-e2ee">
              <strong>End-to-end</strong>
              <p className="muted">Only the people you share it with hold the keys; Hearth cannot read the files. Only for an empty folder. {E2EE_LIMITS}</p>
              {item.size > 0 ? <p className="muted">Empty the folder first.</p>
                : !e2eeSetup ? <div className="actions"><Button onClick={() => setE2eeSetup(true)}>Encrypt end to end</Button></div>
                : <KeysGate why="Encrypting end to end uses your keys.">{(id) => (
                  <div className="actions">
                    <Button kind="primary" busy={busy} onClick={async () => {
                      setBusy(true)
                      setError(null)
                      try {
                        await createFolder(item.path, item.id, id)
                        await load()
                        onChanged()
                      } catch (e) {
                        setError(e)
                      } finally {
                        setBusy(false)
                      }
                    }}>Turn on end-to-end encryption</Button>
                  </div>
                )}</KeysGate>}
              <NotReviewed />
            </div>
          )}
        </>
      )}
      <ErrorText error={error} />
    </div>
  )
}

// AdminEncryption is the admin's overview.
export function AdminEncryption() {
  const d = useData(() => api<{ rest: number; e2ee: number; converting: number; reviewed: boolean }>('GET', '/admin/crypt'))
  if (d.error) return <ErrorText error={d.error} />
  if (!d.data) return <Loading />
  return (
    <div className="stack crypt-settings">
      <h3>Encryption</h3>
      <dl className="kv">
        <dt>Encrypted at rest</dt><dd>{d.data.rest} folders or accounts</dd>
        <dt>End to end</dt><dd>{d.data.e2ee} folders</dd>
        <dt>Converting now</dt><dd>{d.data.converting}</dd>
      </dl>
      <p className="muted">People turn encryption on for their own folders, their whole account or (team admins) team folders, in a folder's details. Encryption at rest uses keys protected by this server's master key (MASTER_KEY_FILE): keep a copy of that file with the backups, or encrypted files cannot be restored.</p>
      <Speed />
      {!d.data.reviewed && <p className="crypt-note" data-testid="not-reviewed">Not independently reviewed yet: the design and the code of Hearth's encryption have had no outside review. Treat end-to-end encryption as a preview until they have.</p>}
    </div>
  )
}

// AccountAtRest is the whole-account switch in Settings: the root of
// one's files encrypted at rest.
export function AccountAtRest() {
  const root = useData(() => api<Item>('GET', '/files/stat?path=%2F'))
  if (root.error) return <ErrorText error={root.error} />
  if (!root.data) return <Loading />
  return (
    <div className="stack">
      <h3>All my files, at rest</h3>
      <EncryptionSection item={root.data} onChanged={() => {}} />
    </div>
  )
}

// Speed measures end-to-end encryption on this device: WebCrypto (what
// Hearth uses) and the core's WebAssembly AES, on 256 MiB in memory.
function Speed() {
  const [r, setR] = useState<null | { webEnc: number; webDec: number; wasmEnc: number; wasmDec: number; same: boolean }>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  return (
    <div className="stack">
      <div className="actions" style={{ justifyContent: 'flex-start' }}>
        <Button busy={busy} onClick={async () => {
          setBusy(true)
          setError(null)
          try {
            setR(await call('bench', { mib: 256 }))
          } catch (e) {
            setError(e)
          } finally {
            setBusy(false)
          }
        }}>Measure end-to-end speed on this device</Button>
      </div>
      {r && (
        <dl className="kv" data-testid="crypt-speed">
          <dt>Encrypt</dt><dd>{r.webEnc} MB/s</dd>
          <dt>Decrypt</dt><dd>{r.webDec} MB/s</dd>
          <dt>Without hardware AES</dt><dd>{r.wasmEnc} / {r.wasmDec} MB/s</dd>
          <dt>Same bytes as the core</dt><dd>{r.same ? 'Yes' : 'No'}</dd>
        </dl>
      )}
      <ErrorText error={error} />
    </div>
  )
}

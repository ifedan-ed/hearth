// A folder's encryption on screen: the Encryption section of its details (off,
// encrypted at rest, end to end; what each means and what stops working).
import { useEffect, useRef, useState } from 'react'
import { api, type Schemas } from '../api/client'
import { useData } from '../lib/data'
import { ask, Button, ErrorText, Loading } from '../ui/ui'
import { NotNow, Waiting } from '../ui/waiting'
import { createFolder } from './e2ee'
import { KeysGate, NotReviewed } from './Keys'
import './crypt.css'

type Item = Schemas['FileItem']
type Crypt = Schemas['Crypt']

const enc = encodeURIComponent

// What an end-to-end folder cannot do, said plainly wherever one is.
export const E2EE_LIMITS = 'Not available in end-to-end folders: server previews, search, the Copilot, Office editing and the desktop and phone sync apps.'

// EncryptionSection is the Encryption section of a folder's details.
export function EncryptionSection({ item, onChanged }: { item: Item; onChanged: () => void }) {
  const [crypt, setCrypt] = useState<Crypt | null | undefined>(undefined)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const [e2eeSetup, setE2eeSetup] = useState(false)
  // The folder shown now: a late answer about another is dropped.
  const shown = useRef(item.path)
  shown.current = item.path
  const load = async () => {
    try {
      const r = await api<{ crypt?: Crypt }>('GET', `/crypt/folder?path=${enc(item.path)}`)
      if (shown.current !== item.path) return
      setCrypt(r.crypt ?? null)
      setError(null)
    } catch (e) {
      if (shown.current === item.path) setError(e)
    }
  }
  useEffect(() => {
    setCrypt(undefined)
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
  }, [crypt, error])

  const set = async (mode: 'rest' | 'none') => {
    if (mode === 'none' && !(await ask('Turn encryption off? The files are decrypted on the server in the background.', 'Turn off'))) return
    setBusy(true)
    setError(null)
    try {
      setCrypt((await api<{ crypt?: Crypt }>('PUT', '/crypt/folder', { path: item.path, mode })).crypt ?? null)
      onChanged()
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }

  if (crypt === undefined) return <Waiting error={error} retry={load} />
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

// AccountAtRest is the whole-account switch in Settings: the root of
// one's files encrypted at rest.
export function AccountAtRest() {
  const root = useData(() => api<Item>('GET', '/files/stat?path=%2F'))
  if (root.error) return <NotNow error={root.error} retry={root.reload} />
  if (!root.data) return <Loading />
  return <EncryptionSection item={root.data} onChanged={() => {}} />
}

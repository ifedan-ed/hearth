// The Encryption section of Settings: the whole account at rest, and one's
// end-to-end keys.
import { AccountAtRest } from './Folder'
import { KeysSettings } from './Keys'

export function EncryptionSettings() {
  return (
    <div className="stack" style={{ gap: 28 }}>
      <AccountAtRest />
      <KeysSettings />
    </div>
  )
}

// The Encryption section of Settings: the whole account at rest, and one's
// end-to-end keys. Administration's (Admin.tsx) comes in this chunk too.
import { SettingsGroup, SettingsPad } from '../shell/Sections'
import { AccountAtRest } from './Folder'
import { KeysSettings, NotReviewed } from './Keys'

export { AdminEncryption } from './Admin'

export function EncryptionSettings() {
  return (
    <div className="stack">
      <SettingsGroup title="All my files, at rest"><SettingsPad><AccountAtRest /></SettingsPad></SettingsGroup>
      <SettingsGroup title="End-to-end encryption keys"><SettingsPad><KeysSettings /></SettingsPad></SettingsGroup>
      <NotReviewed />
    </div>
  )
}

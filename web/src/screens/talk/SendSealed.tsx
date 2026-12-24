// Send to a chat, on a file of an end-to-end folder (screens/files/
// E2EEBrowser.tsx). Such a file cannot be shared by a card: its folder is
// shared as a whole, with people who then hold its key. So a copy goes:
// opened on this device and sealed into the chat, as Upload from device
// seals one. Encrypted chats only: a Standard chat's messages carry their
// files' keys where Hearth can read them. Its own chunk, fetched when it
// is chosen.
import type { Folder } from '../../crypt/e2ee'
import { decrypt } from '../../crypt/e2ee'
import { sendDeviceFile } from './attach'
import { ChatSend } from './sendto'

export default function SendSealed({ folder, name, onClose }: { folder: Folder; name: string; onClose: () => void }) {
  const e = folder.entries[name]
  return (
    <ChatSend title="Send to a chat" only={(r) => !r.standard} onClose={onClose} send={async (r) => {
      const b = await decrypt(folder, name)
      await sendDeviceFile(r.id, new File([b], e.name, { type: e.mime, lastModified: e.mtime * 1000 }), 0, true)
    }}>
      <p className="muted">A copy of {e.name}, to an Encrypted chat</p>
    </ChatSend>
  )
}

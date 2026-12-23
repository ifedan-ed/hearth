// The text editors' source (textRead.tsx) for a file of an end-to-end
// folder: read and opened here, sealed again here on Save. What reaches
// the server is what every other write there sends: sealed bytes under a
// random name, with If-Match, and the sealed metadata.
import { decrypt, replace, upload, type Entry, type Folder } from '../../crypt/e2ee'
import { filesApi, type Item } from './fapi'
import { join, parent } from './paths'
import type { TextSource } from './textRead'

// asItem is a file's row with its real name, type and size, for the
// viewers. It stays on this device.
export const asItem = (it: Item, e: Entry): Item => ({ ...it, name: e.name, mime: e.mime, size: e.size })

export function sealedText(f: Folder, name: string, item: Item, o: { download: () => void; changed: () => void }): TextSource {
  return {
    read: async () => {
      const { etag } = await filesApi.stat(item.path)
      const blob = await decrypt(f, name, etag)
      return { bytes: new Uint8Array(await blob.arrayBuffer()), etag }
    },
    save: async (content, etag) => {
      const saved = await replace(f.root, name, content, (sealed) => filesApi.save(item.path, sealed, etag, item.id))
      o.changed()
      return { etag: saved.etag, size: content.size }
    },
    create: async (label, content) => {
      let made: Item | undefined
      const file = new File([content], label, { type: content.type, lastModified: Date.now() })
      await upload(f.root, f.entries[name]?.parent ?? '', file, async (sealed, dest) => { made = await filesApi.create(dest, sealed) })
      o.changed()
      return { ...made!, path: join(parent(item.path), made!.name), name: label, mime: content.type, size: content.size }
    },
    download: o.download,
  }
}

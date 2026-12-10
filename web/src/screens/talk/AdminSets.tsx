// Administration, Talk: the sticker packs people brought in from Telegram
// (internal/talk stickersets.go). A pack is kept once for the whole
// server: here is each with what it weighs and how many people have it
// in their picker, and its removal, which takes it from all of them.
// Loaded with the Talk admin page, as its own chunk.
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { ErrorText, IconButton, Loading, ask, useAction } from '../../ui/ui'

type Packs = { canImport: boolean; videos: boolean; sets: Schemas['TalkAdminStickerSet'][] }
type Pack = Packs['sets'][number]

const weight = (n: number) => (n < 1024 * 1024 ? `${Math.max(1, Math.round(n / 1024))} KB` : `${(n / 1024 / 1024).toFixed(1)} MB`)

// A pack's line: how far it is, what it weighs, who has it.
const facts = (p: Pack) =>
  [p.state === 'failed' ? p.error || 'Not added' : p.state === 'fetching' ? `Importing ${p.stickers} of ${p.total}` : p.stickers === 1 ? '1 sticker' : `${p.stickers} stickers`,
    p.bytes > 0 && weight(p.bytes), `${p.people} ${p.people === 1 ? 'person' : 'people'}`, p.addedBy && `added by ${p.addedBy}`].filter(Boolean).join(' · ')

export default function AdminSets() {
  const { data, error, reload } = useData(() => api<Packs>('GET', '/admin/talk/sticker-sets'))
  const drop = useAction(async (p: Pack) => {
    if (!(await ask(`Remove ${p.title || p.name} for everyone?`, 'Remove'))) return
    await api('DELETE', `/admin/talk/sticker-sets/${p.id}`)
    await reload()
  })
  if (error) return <ErrorText error={error} />
  if (!data) return <Loading />
  return (
    <>
      <h2 className="talk-details-h">Packs from Telegram</h2>
      {!data.canImport ? <p className="muted">TELEGRAM_BOT_TOKEN is not set</p> : !data.videos && <p className="muted">FFMPEG_PATH is not set: video stickers are left out</p>}
      <ErrorText error={drop.error} />
      {data.sets.map((p) => (
        <section key={p.id} className="talk-admin-pack" aria-label={p.title || p.name}>
          <div className="talk-admin-pack-head">
            <span className="talk-admin-set"><strong>{p.title || p.name}</strong><span className="muted">{facts(p)}</span></span>
            <IconButton icon="trash" label={`Remove ${p.title || p.name}`} disabled={drop.busy} onClick={() => void drop.run(p)} />
          </div>
        </section>
      ))}
    </>
  )
}

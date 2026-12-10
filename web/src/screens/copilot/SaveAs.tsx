// "Save as" under an answer: the formats an answer saves to (Markdown,
// PDF, Word, PowerPoint, and Excel from its tables; a text with no
// table is refused and says so), as a menu at the
// button. The server writes the answer as stored, with the sources it
// cites listed at its end, in the person's Copilot folder under a
// name no file there has (POST /copilot/chats/{id}/runs/{run}/save);
// the click is the person's yes, so there is no second card. Loaded the
// first time the button is pressed, never with the panel.
import { api, ApiError } from '../../api/client'
import { navigate } from '../../lib/router'
import type { IconName } from '../../ui/icons'
import { RowMenu } from '../../ui/rowmenu'
import { toast } from '../../ui/ui'
import { revealOpened } from './reveal'

const formats: { format: string; label: string; icon: IconName }[] = [
  { format: 'md', label: 'Markdown', icon: 'doc' },
  { format: 'pdf', label: 'PDF', icon: 'pdf' },
  { format: 'docx', label: 'Word document', icon: 'doc' },
  { format: 'pptx', label: 'PowerPoint', icon: 'slides' },
  { format: 'xlsx', label: 'Excel', icon: 'sheet' },
]

type Props = { chat: number; run: number; anchor: HTMLElement; onClose: () => void }

/** SaveAs is the menu of formats; picking one saves and says where. */
export default function SaveAs({ chat, run, anchor, onClose }: Props) {
  const r = anchor.getBoundingClientRect()
  const save = async (format: string) => {
    try {
      const f = await api<{ id: number; path: string; name: string }>('POST', `/copilot/chats/${chat}/runs/${run}/save`, { format })
      // Show: the file in its folder, selected (Files, /files/id/<id>).
      toast(`Saved as ${f.path}`, {
        label: 'Show',
        run: () => {
          revealOpened()
          navigate(`/files/id/${f.id}`)
        },
      })
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not save the answer')
    }
  }
  return <RowMenu at={{ x: r.left, y: r.bottom + 4 }} close={onClose}
    actions={formats.map((f) => ({ label: f.label, icon: f.icon, run: () => void save(f.format) }))} />
}

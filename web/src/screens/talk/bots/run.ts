// Sending a slash command (bots/commands.ts) and saying its answer.
import { api, type Schemas } from '../../../api/client'
import { toast } from '../../../ui/ui'

// runCommand sends a command and says its answer; false when it was
// refused (the text is then kept for the person to fix).
export async function runCommand(room: number, text: string, thread = 0): Promise<boolean> {
  try {
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone
    const r = await api<Schemas['TalkBotsSaid']>('POST', `/talk/rooms/${room}/commands`, { text: text.trim(), thread, zone })
    if (!r.seq) toast(r.said)
    return true
  } catch (e) {
    toast(e instanceof Error ? e.message : 'Not done')
    return false
  }
}

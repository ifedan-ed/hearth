// Sending a slash command (bots/commands.ts) and saying its answer.
import { api, type Schemas } from '../../../api/client'
import { toast } from '../../../ui/ui'
import { fill } from './commands'

// Give back a refused command to fix, unless a new draft has begun.
export async function runCommand(room: number, text: string, thread: number, field: HTMLTextAreaElement) {
  try {
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone
    const r = await api<Schemas['TalkBotsSaid']>('POST', `/talk/rooms/${room}/commands`, { text: text.trim(), thread, zone })
    if (!r.seq) toast(r.said)
  } catch (e) {
    toast(e instanceof Error ? e.message : 'Not done')
    if (!field.value && field.isConnected) fill(field, text)
  }
}

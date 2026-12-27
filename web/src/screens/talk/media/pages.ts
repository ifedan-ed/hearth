// A page of the messages that carry media, files or voice, newest first
// before a message's number, opened on this device: the server lists
// sealed messages and never knows what is in them. For the chat details'
// sections and the viewer's Previous and Next.
import { api, type Schemas } from '../../../api/client'
import { call } from '../crypt'
import { richOf } from '../store'
import type { Rich } from './types'

export type Kind = 'media' | 'file' | 'voice'
export type Entry = { seq: number; at: string; sender: number; rich: Rich }

export async function mediaPage(room: number, kind: Kind, before: number, size: number): Promise<{ items: Entry[]; more: boolean; before: number }> {
  const page = await api<Schemas['TalkPage']>('GET', `/talk/rooms/${room}/media?kind=${kind}&before=${before}&limit=${size}`)
  if (page.signers.length) await call('signers', { signers: page.signers })
  const opened = page.messages.length ? await call('open', { room, messages: page.messages }) : []
  const items = page.messages.map((m, i): Entry | null => {
    const p = opened[i]?.ok ? opened[i].payload : undefined
    return p ? { seq: m.seq, at: m.at, sender: m.sender, rich: richOf(p) } : null
  }).filter((x): x is Entry => !!x)
  return { items, more: page.more, before: page.messages.length ? page.messages[page.messages.length - 1].seq : before }
}

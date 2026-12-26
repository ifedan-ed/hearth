// The Copilot's API (internal/httpapi/copilot.go; docs/copilot-v2.md,
// "S3a as built"): chats and their windows, branches, folders,
// attachments, models, settings, and the turn's event stream, read as it
// arrives.
import { api, ApiError, csrfToken, type Schemas } from '../../api/client'

export type TurnEvent = Schemas['TurnEvent']
export type ChatItem = Schemas['ChatItem']
export type ChatSource = Schemas['ChatSource']
export type ChatInfo = Schemas['ChatInfo']
export type Chat = Schemas['Chat']
export type ChatTurn = Schemas['ChatTurn']
export type RunInfo = Schemas['RunInfo']
export type ChatFolder = Schemas['ChatFolder']
export type ChatAttachment = Schemas['ChatAttachment']
export type ModelInfo = Schemas['ModelInfo']
export type ActionView = Schemas['ActionView']
export type ToolStep = Schemas['ToolStep']
export type Settings = Schemas['CopilotSettings']

/** ListQuery picks chats for the history (every field may be left out). */
export type ListQuery = { q?: string; folder?: number | 'none'; pinned?: boolean; archived?: boolean; before?: string; limit?: number }

/** Window is the part of a chat to fetch: the newest turns, or those above a question. */
export type Window = { turns?: number; before?: number; at?: number }

const query = (o: Record<string, string | number | boolean | undefined>) => {
  const p = new URLSearchParams()
  for (const [k, v] of Object.entries(o)) if (v !== undefined && v !== '') p.set(k, String(v))
  const s = p.toString()
  return s ? '?' + s : ''
}

export const capi = {
  chats: (q: ListQuery = {}) => api<Schemas['ChatList']>('GET', '/copilot/chats' + query(q)),
  chat: (id: number, w: Window = {}) => api<Chat>('GET', `/copilot/chats/${id}` + query(w)),
  shared: (token: string, w: Window = {}) => api<Chat>('GET', `/copilot/shared/${encodeURIComponent(token)}` + query(w)),
  change: (id: number, patch: { title?: string; folder?: number; pinned?: boolean; archived?: boolean }) => api<ChatInfo>('PATCH', `/copilot/chats/${id}`, patch),
  branch: (id: number, to: { message: number } | { run: number }, turns: number) => api<Chat>('POST', `/copilot/chats/${id}/branch` + query({ turns }), to),
  stop: (id: number) => api('POST', `/copilot/chats/${id}/stop`),
  share: (id: number, on: boolean) => api<ChatInfo>('PUT', `/copilot/chats/${id}/share`, { on }),
  remove: (id: number) => api('DELETE', `/copilot/chats/${id}`),
  folders: () => api<{ folders: ChatFolder[] }>('GET', '/copilot/folders').then((r) => r.folders),
  addFolder: (name: string) => api<ChatFolder>('POST', '/copilot/folders', { name }),
  renameFolder: (id: number, name: string) => api<ChatFolder>('PATCH', `/copilot/folders/${id}`, { name }),
  removeFolder: (id: number) => api('DELETE', `/copilot/folders/${id}`),
  upload: (f: File, onProgress?: (sent: number) => void) =>
    api<ChatAttachment>('POST', '/copilot/attachments/upload' + query({ name: f.name || 'pasted' }), undefined, { raw: f, type: f.type || 'application/octet-stream', onProgress }),
  unattach: (id: number) => api('DELETE', `/copilot/attachments/${id}`),
  preview: (id: number, side = 128) => `/api/v1/copilot/attachments/${id}/preview?w=${side}`,
  // The chat's own reads of the person's model and the list; the
  // settings sections have theirs (sapi.ts), so the settings page and the
  // chat share no chunk (one more chunk would be one more name on the
  // first page's preload list).
  settings: () => api<Settings>('GET', '/me/copilot'),
  models: () => api<Schemas['CopilotModelsOutputBody']>('GET', '/copilot/models'),
}

/**
 * streamTurn posts a request whose answer is a turn's event stream and
 * hands each event to onEvent as it arrives. A refusal before the stream
 * (the chat is busy, the Copilot is off) is thrown as ApiError; a stop
 * (signal) ends it quietly.
 */
export async function streamTurn(path: string, body: unknown, onEvent: (e: TurnEvent) => void, signal: AbortSignal): Promise<void> {
  let res: Response
  try {
    res = await fetch('/api/v1' + path, {
      method: 'POST', body: JSON.stringify(body), signal, credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfToken() },
    })
  } catch (e) {
    if (signal.aborted) return
    throw e
  }
  if (!res.ok || !res.body) {
    const data = await res.json().catch(() => ({}))
    throw new ApiError(res.status, data.code ?? 'error', data.message ?? res.statusText)
  }
  const reader = res.body.getReader()
  const decoder = new TextDecoder()
  let buf = ''
  try {
    for (;;) {
      const { value, done } = await reader.read()
      if (done) break
      buf += decoder.decode(value, { stream: true })
      // Events are separated by a blank line; ": keepalive" lines are
      // comments.
      let cut: number
      while ((cut = buf.indexOf('\n\n')) >= 0) {
        const block = buf.slice(0, cut)
        buf = buf.slice(cut + 2)
        for (const line of block.split('\n')) {
          if (line.startsWith('data: ')) onEvent(JSON.parse(line.slice(6)) as TurnEvent)
        }
      }
    }
  } catch (e) {
    if (signal.aborted) return
    throw e
  }
}

/** Chats being deleted, waiting out their Undo: id to timer. */
export const deleting = new Map<number, number>()

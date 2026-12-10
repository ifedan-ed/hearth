// The AI Tools' requests (hearth-ai): the chat models and the person's
// own, a quick action (POST /office/assistant/task, nothing kept), the
// chat beside the document (an ordinary Copilot chat, POST /copilot/send
// with the document's text as it is now), and a decision on an action
// the chat proposed. Streams are read here and passed on event by event
// (the Copilot's own TurnEvents), so the add-in shows words as they come.
// Everything goes through LiteLLM on the server; nothing here names a
// provider.
import { capi, streamTurn, type TurnEvent } from '../../copilot/capi'
import { str, unknownOp, type Handler } from './handler'

/** MAX_DOCUMENT is the server's limit on a document's text
 * (copilot.MaxDocument), checked here so a long document is cut, not
 * refused. */
const MAX_DOCUMENT = 240_000

/** models is the chat models LiteLLM offers and the person's own model:
 * the picker's list and its first choice (never a model picked here). */
async function models() {
  const [m, s] = await Promise.all([capi.models(), capi.settings()])
  return { models: m.models, model: s.model === 'instance' ? s.defaultModel : s.model, chat: s.available }
}

export const handle: Handler = async (op, args, io) => {
  switch (op) {
    case 'models':
      return models()
    case 'task': {
      let done: TurnEvent | null = null
      let failed = ''
      await streamTurn('/office/assistant/task', { model: str(args.model), system: str(args.system), user: str(args.user) }, (e) => {
        if (e.type === 'done') done = e
        else if (e.type === 'error') failed = e.error ?? 'The model could not answer.'
        else io.part(e)
      }, io.signal)
      // A failure after the first words comes in the stream, as its end.
      if (failed) throw new Error(failed)
      const d = done as TurnEvent | null
      return { model: d?.run?.model ?? '', firstMs: d?.firstMs ?? 0 }
    }
    case 'chat': {
      const doc = args.document as { name?: unknown; text?: unknown } | undefined
      let chat = typeof args.chat === 'number' ? args.chat : 0
      const body = {
        chat, text: str(args.text), model: str(args.model), key: str(args.key), page: 'Office: ' + str(doc?.name),
        // The file it is: the Copilot leaves the text out when the person
        // keeps it out of where that file lies (Files or Notes off).
        document: doc ? { file: io.file, name: str(doc.name).slice(0, 300), text: str(doc.text).slice(0, MAX_DOCUMENT) } : undefined,
      }
      await streamTurn('/copilot/send', body, (e) => {
        if (e.type === 'chat' && e.chat) chat = e.chat.id
        io.part(e)
      }, io.signal)
      return { chat }
    }
    case 'decide': {
      const chat = Number(args.chat), action = Number(args.action)
      if (!chat || !action) throw new Error('No such action.')
      await streamTurn(`/copilot/chats/${chat}/actions/${action}`, { run: !!args.yes }, io.part, io.signal)
      return { chat }
    }
    case 'stop': {
      const chat = Number(args.chat)
      if (chat) await capi.stop(chat)
      return null
    }
  }
  return unknownOp(op)
}
